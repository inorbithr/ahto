// Settings: every ahto setting in one place, searchable. The layout (2026-11-23): the command-bar search through every pane, the "Needs attention" strip, the
// panes on the left (one scrolling row on a phone), rows of label, help and control, the Info panel per
// setting, the file view and one amber dot for a changed value. The class strings follow the SDK frame.
//
// What differs: the rows here only show. The gateway reports env, listen, allow_remote, TLS on or off and the
// surfaces that are on (GET /v1/base/info); those rows are live and the amber dot marks one that differs from
// its default. Every other row shows its default, and its Info panel says where to change it. The rows
// themselves are in settings-data.ts. The one pane that writes is Agents and connections (views/agents-pane.tsx,
// RFC 0016), through the settings API (GET and POST /v1/settings, RFC 0011).
import { cn } from "@inorbithr/ui/frame/cn";
import { Bot, CircleAlert, Code, Database, FileCode, Info, Layers, Monitor, Network, Search, SlidersHorizontal, X } from "lucide-react";
import { type ComponentType, type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import type { Gateway } from "../api.ts";
import { SIMPLE_MODE, setDevMode, useDevMode } from "../devmode.ts";
import { READ_ONLY, RPC, serverText } from "../api.ts";
import { bytesText } from "../format.ts";
import { type RepoLake, totalsOf } from "../lake-data.ts";
import { useNow } from "../pages.tsx";
import { setSyncSchedule } from "../source.ts";
import { syncOf, untilText } from "../sync.ts";
import { NeedsYou } from "../needs-you.tsx";
import { type Need, useAllowed, useNotifications } from "../notifications.tsx";
import { Card, Dot, FIELD, GLASS, KeyHint, PICKED, PageHead, Pill, Seg, Switch, outlineButton } from "../parts.tsx";
import { ALL, EXTRA, type Pane, type PaneId, type SettingRow, matchesQuery, rowsFor, same, show, yamlOf } from "../settings-data.ts";
import { PICK_KEY } from "../agents.ts";
import { HOME_KEYS } from "../home-layout.ts";
import { PINS_KEY } from "../pins.ts";
import { THEME_KEY, setTheme, useTheme } from "../theme.ts";
import { AboutCard, AboutSystem } from "./about.tsx";
import { AgentsPane } from "./agents-pane.tsx";
import { IntervalSelect, openAdd, plural, TOOK_KEY, useLake } from "./lake.tsx";
import { shortName } from "./workbench.tsx";

/** What Reset layout clears: the keys devmode.ts, theme.ts, pins.ts, home-layout.ts, agents.ts, views/workbench.tsx and the lake's preloader write. */
const KEYS = ["ahto.devmode", THEME_KEY, "ahto.workbench.inspector", TOOK_KEY, PINS_KEY, PICK_KEY, ...HOME_KEYS];
/** Keys the old sidebar wrote (removed 2026-11-24); Reset still clears them. */
const OLD_KEYS = ["ahto.nav.v1", "ahto.sidebar"];

const ICONS: Record<PaneId, ComponentType<{ className?: string }>> = {
  lake: Layers,
  agents: Bot,
  interface: Monitor,
  mode: Code,
  general: SlidersHorizontal,
  gateway: Network,
  backends: Database,
  developer: FileCode,
  about: Info,
};

const EYEBROW_NAV = "text-muted-foreground px-2.5 pt-1.5 pb-1 font-mono text-[10.5px] tracking-[0.12em] uppercase";

/** The nav's groups, as the design's Settings board has them; the foot pane sits apart at the bottom. */
const GROUPS: [Pane["group"], string][] = [
  ["ahto", "ahto"],
  ["dev", "For developers"],
  ["foot", ""],
];

const paneOf = (v: string | null | undefined): PaneId | null => ALL.find((p) => p.id === v)?.id ?? null;
/** The pane a need belongs to, for the warn dot in the pane list. */
const needPane = (n: Need): PaneId => (n.id.startsWith("backend:") ? "backends" : "gateway");
const changed = (s: SettingRow) => s.live && !same(s.value, s.default);

export function SettingsPage({ pane }: { pane: string }) {
  const [q, setQ] = useState("");
  const [open, setOpenState] = useState<PaneId>(() => paneOf(pane) ?? "lake");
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

  const rows = useMemo(() => rowsFor(info), [info]);
  const go = (key: string) => {
    const s = rows.find((x) => x.key === key);
    if (!s) return;
    setQ("");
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

  const paneRows = (p: Pane) => rows.filter((s) => s.pane === p.id);
  const hits = (p: Pane) => paneRows(p).filter((s) => matchesQuery(s, p.label, q));
  const extraHit = (p: Pane) => !!q.trim() && `${p.label} ${EXTRA[p.id] ?? ""}`.toLowerCase().includes(q.trim().toLowerCase());
  const needle = q.trim();
  const shown = needle
    ? ALL.map((p) => ({ pane: p, items: hits(p), extra: extraHit(p) })).filter((x) => x.items.length || x.extra)
    : ALL.filter((p) => p.id === open).map((p) => ({ pane: p, items: paneRows(p), extra: true }));
  const live = rows.filter((s) => s.live).length;

  return (
    <div className="mx-auto w-full max-w-6xl px-6 py-6">
      <PageHead
        eyebrow="System · settings"
        title="Settings"
        lede="Every setting in one place, searchable. Each says what it does, its default and what uses it. Most are read only here: set them in the config YAML or an AHTO_ variable, then restart the gateway. Agents and connections are changed here."
        aside={
          <span className="text-muted-foreground flex items-center gap-2 font-mono text-[11.5px] tabular-nums">
            <Dot tone={gateway.error ? "warn" : "running"} className={cn(!gateway.error && "animate-pulse")} />
            {gateway.error && !info ? "not answering" : `${rows.length} settings · ${live} live · ${info?.environment ?? "…"}`}
          </span>
        }
      />

      <div className="mt-5">
        {/* Command bar: one search through every pane (Mac settings search, as a command bar). */}
        <label className={cn(GLASS, "focus-within:ring-ring/40 flex h-11 items-center gap-3 rounded-xl border px-4 shadow-sm focus-within:ring-[3px]")}>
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
            placeholder="Search settings, keys or what uses them"
            aria-label="Search settings"
            className="placeholder:text-muted-foreground min-w-0 flex-1 bg-transparent text-[13.5px] outline-none"
          />
          {q ? (
            <>
              <span className="text-muted-foreground font-mono text-[11px] tabular-nums">{shown.reduce((n, x) => n + x.items.length, 0)} found · ↵ opens the first</span>
              <button type="button" onClick={() => setQ("")} aria-label="Clear search" className="text-muted-foreground hover:text-foreground">
                <X className="size-4" />
              </button>
            </>
          ) : (
            <KeyHint combo="/" />
          )}
        </label>

        {gateway.error && !info && (
          <p className="text-muted-foreground mt-3 flex items-center gap-2 text-[12.5px]">
            <CircleAlert className="text-warning size-4" /> The gateway is not answering, so every row shows its default for development. Start it with `mise run dev` or `ahto serve`.
          </p>
        )}

        {needs.length > 0 && <NeedsYou compact className="mt-3" needs={needs} />}

        {/* Side by side from md up; on a phone the panes become one row that scrolls. */}
        <div className="mt-4 flex flex-col gap-4 md:flex-row md:items-start md:gap-5">
          <nav aria-label="Settings panes" className={cn(GLASS, "shrink-0 rounded-xl border p-1.5 shadow-xs md:sticky md:top-2 md:w-56")}>
            <ul className="flex gap-0.5 overflow-x-auto md:flex-col">
              {GROUPS.flatMap(([group, heading]) => [
                group === "foot" ? (
                  <li key="g-foot" aria-hidden className="hidden md:my-1.5 md:block md:border-t" />
                ) : (
                  <li key={`g-${group}`} className={cn(EYEBROW_NAV, "hidden md:block", group !== "ahto" && "md:mt-2")}>
                    {heading}
                  </li>
                ),
                ...ALL.filter((p) => p.group === group).map((p) => {
                const Icon = ICONS[p.id];
                const mine = paneRows(p);
                const n = needle ? hits(p).length + (extraHit(p) && !mine.length ? 1 : 0) : null;
                const active = !needle && open === p.id;
                const flagged = needs.some((x) => needPane(x) === p.id);
                const edited = mine.some(changed);
                return (
                  <li key={p.id} className="shrink-0">
                    <button
                      type="button"
                      onClick={() => {
                        setQ("");
                        setFocus(null);
                        setOpen(p.id);
                      }}
                      aria-current={active ? "page" : undefined}
                      className={cn(
                        "ring-ring/50 flex h-8 w-full items-center gap-2.5 rounded-md border px-2.5 text-left text-[13px] whitespace-nowrap outline-none focus-visible:ring-2",
                        active ? cn(PICKED, "font-medium") : "hover:bg-muted border-transparent",
                        n === 0 && "pointer-events-none opacity-35",
                      )}
                    >
                      <Icon className="size-4 shrink-0" />
                      <span className="flex-1 truncate">{p.label}</span>
                      {n ? (
                        <span className="font-mono text-[11px] tabular-nums opacity-70">{n}</span>
                      ) : flagged ? (
                        <Dot tone="warn" title="Needs attention" />
                      ) : edited ? (
                        <span title="Changed from the default" className="size-1.5 rounded-full bg-[var(--brand-amber)] shadow-[0_0_8px_var(--brand-amber)]" />
                      ) : null}
                    </button>
                  </li>
                );
                }),
              ])}
            </ul>
          </nav>

          <div className="min-w-0 flex-1 space-y-5">
            {shown.length ? (
              shown.map(({ pane: p, items }) => (
                <section key={p.id}>
                  <PaneTitle pane={p} onOpen={needle ? () => (setQ(""), setOpen(p.id)) : undefined} />
                  {(!needle || !items.length) && <PaneLive id={p.id} g={gateway.data} error={gateway.error} />}
                  {items.length > 0 && <Rows items={items} focus={focus} dev={dev} />}
                  {(!needle || !items.length) && <PaneExtra id={p.id} dev={dev} rows={rows} g={gateway.data} error={gateway.error} />}
                </section>
              ))
            ) : (
              <p className="text-muted-foreground py-10 text-center text-[13px]">Nothing matches “{q}”.</p>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}

function PaneTitle({ pane, onOpen }: { pane: Pane; onOpen?: () => void }) {
  const Icon = ICONS[pane.id];
  return (
    <div className="mb-2 flex items-center gap-2.5 px-1">
      <Icon className="text-muted-foreground size-5" />
      <div className="min-w-0">
        <h2 className="text-[17px] leading-tight font-semibold tracking-[-0.01em]">
          {onOpen ? (
            <button type="button" onClick={onOpen} className="hover:underline">
              {pane.label}
            </button>
          ) : (
            pane.label
          )}
        </h2>
        <p className="text-muted-foreground text-[12.5px]">{pane.blurb}</p>
      </div>
    </div>
  );
}

function LiveRow({ label, desc, children }: { label: string; desc?: ReactNode; children?: ReactNode }) {
  return (
    <li className="flex items-center gap-4 px-4 py-2.5">
      <div className="min-w-0 flex-1">
        <div className="text-[13.5px] font-medium">{label}</div>
        {desc ? <div className="text-muted-foreground text-[12.5px] text-pretty">{desc}</div> : null}
      </div>
      {children != null ? <div className="flex max-w-[min(24rem,50%)] shrink-0 items-center justify-end gap-3">{children}</div> : null}
    </li>
  );
}

const liveCard = (rows: ReactNode) => (
  <Card className={cn(GLASS, "mb-3")} bodyClass="p-0">
    <ul className="divide-y">{rows}</ul>
  </Card>
);

const Value = ({ children }: { children: ReactNode }) => <span className="text-muted-foreground truncate font-mono text-[12.5px]">{children}</span>;

/** Shown above a pane's rows: what the gateway says now. */
function PaneLive({ id, g, error }: { id: PaneId; g: Gateway | null; error: string | null }) {
  if (id === "gateway")
    return liveCard(
      <>
        <LiveRow label="Health" desc={error ? error : g ? "GET /healthz answers." : "Asking…"}>
          {error ? <Pill tone="bad">not answering</Pill> : g ? <Pill tone="live">{g.health.status}</Pill> : <Value>…</Value>}
        </LiveRow>
        <LiveRow label="Surfaces on" desc="The ways in the running gateway serves.">
          <Value>{g ? g.info.surfaces.map((s) => s.name).join(", ") || "none" : "…"}</Value>
        </LiveRow>
      </>,
    );
  if (id === "backends") {
    const list = g?.services.backends ?? [];
    return liveCard(
      list.length ? (
        list.map((b) => (
          <LiveRow key={b.name} label={b.name} desc={b.error || `${b.address || "built in"} · ${b.services.length} services`}>
            <Pill tone={b.ready ? "live" : "bad"}>{b.ready ? "ready" : "not ready"}</Pill>
          </LiveRow>
        ))
      ) : (
        <LiveRow label="Backends" desc={error ? "The gateway is not answering." : g ? "None configured under protocol.services." : "Asking…"} />
      ),
    );
  }
  return null;
}

/** What a pane shows below its rows: this browser's settings, the file as text, what ahto is. */
function PaneExtra({ id, dev, rows, g, error }: { id: PaneId; dev: boolean; rows: SettingRow[]; g: Gateway | null; error: string | null }) {
  if (id === "lake") return <LakePane rows={rows} />;
  if (id === "agents") return <AgentsPane info={g?.info ?? null} />;
  if (id === "interface") return <InterfacePane />;
  if (id === "mode") return <ModePane dev={dev} />;
  if (id === "developer") return <DeveloperPane rows={rows} />;
  if (id === "about")
    return (
      <>
        <AboutCard g={g} error={error} />
        <AboutSystem g={g} error={error} />
      </>
    );
  if (id === "backends")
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
    <LiveRow label={shortName(r.repo)} desc={error ? <span className="text-destructive">{error}</span> : desc}>
      <IntervalSelect label={`How often ${shortName(r.repo)} syncs`} value={interval} onChange={change} disabled={!can || busy || !sync} />
    </LiveRow>
  );
}

/** Lake and repositories: the lake's own numbers, where it is kept, and each repository's sync schedule. */
function LakePane({ rows }: { rows: SettingRow[] }) {
  const lake = useLake();
  const t = lake.data ? totalsOf(lake.data) : null;
  const path = rows.find((s) => s.key === "adapters.duckdb.path");
  const where = typeof path?.value === "string" ? path.value : "";
  return (
    <>
      {liveCard(
        <>
          <LiveRow label="Name" desc="What the lake is called on this Mac.">
            <Value>Local lake</Value>
          </LiveRow>
          <LiveRow
            label="Kept in"
            desc={
              <>
                The DuckDB database file (<span className="font-mono">adapters.duckdb.path</span>). Empty keeps the lake in memory, gone after a restart.
              </>
            }
          >
            <Value>{where ? `${where}${path?.live ? "" : " (default)"}` : `in memory${path?.live ? "" : " (default)"}`}</Value>
          </LiveRow>
          <LiveRow label="Holds" desc="Counted from the lake as it is now.">
            <Value>
              {lake.error
                ? "not answering"
                : t
                  ? `${plural(t.repos, "repository", "repositories")} · ${plural(t.changes, "change")} · ${bytesText(t.size)}`
                  : "…"}
            </Value>
          </LiveRow>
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
            <LiveRow label="Repositories" desc="The lake is not answering." />
          ) : !lake.data ? (
            <LiveRow label="Repositories" desc="Reading the lake…" />
          ) : !lake.data.length ? (
            <LiveRow label="No repositories yet" desc="Add one to give it a schedule.">
              <button type="button" onClick={() => openAdd()} className={outlineButton}>
                Add a repository
              </button>
            </LiveRow>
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

/** Developer mode: setting keys and Info panels open, and the pages for developers. Parked on while Simple mode is. */
function ModePane({ dev }: { dev: boolean }) {
  return liveCard(
    <LiveRow
      label="Developer mode"
      desc={
        SIMPLE_MODE
          ? "Shows every setting's key and Info panel, and the Gateway, Backends and Config file pages. Off for everyday use."
          : "Shows every setting's key and Info panel, and the Gateway, Backends and Config file pages. Always on for now: Simple mode is parked."
      }
    >
      <Switch on={dev} label="Developer mode" onChange={SIMPLE_MODE ? setDevMode : undefined} />
    </LiveRow>,
  );
}

/** Appearance: the theme and the layout, kept in this browser only. */
function InterfacePane() {
  const theme = useTheme();
  const reset = () => {
    try {
      [...KEYS, ...OLD_KEYS].forEach((k) => (localStorage.removeItem(k), localStorage.removeItem(`${k}.prev`)));
    } catch {
      /* no storage: nothing was kept */
    }
    location.reload();
  };
  return (
    <Card className={GLASS} bodyClass="p-0">
      <div className="flex items-center gap-4 border-b px-4 py-3">
        <div className="min-w-0 flex-1">
          <p className="text-[13.5px] font-medium">Theme</p>
          <p className="text-muted-foreground text-[12.5px]">Light, dark, or as this Mac is set.</p>
        </div>
        <Seg value={theme} options={[["light", "Light"], ["dark", "Dark"], ["system", "System"]]} onChange={setTheme} label="Theme" />
      </div>
      <div className="flex items-center gap-4 px-4 py-3">
        <div className="min-w-0 flex-1">
          <p className="text-[13.5px] font-medium">Reset the layout</p>
          <p className="text-muted-foreground text-[12.5px]">
            Puts the theme, Developer mode and the workbench's inspector (⌘J) back to how they start, and forgets how long the lake took to read.
          </p>
          <p className="text-muted-foreground mt-1 font-mono text-[11px]">{KEYS.join(", ")}</p>
        </div>
        <button type="button" className={outlineButton} onClick={reset}>
          Reset
        </button>
      </div>
    </Card>
  );
}

function DeveloperPane({ rows }: { rows: SettingRow[] }) {
  const [asText, setAsText] = useState(true);
  const file = useMemo(() => yamlOf(rows), [rows]);
  return (
    <>
      <Card className={GLASS} bodyClass="p-0">
        <div className="flex items-center gap-4 px-4 py-3">
          <div className="min-w-0 flex-1">
            <p className="text-[13.5px] font-medium">The file as text</p>
            <p className="text-muted-foreground text-[12.5px]">
              The settings as a config YAML, for <span className="font-mono">--config</span> or AHTO_CONFIG. Values the gateway reports are as it runs; the rest are
              marked default. <span className="font-mono">ahto config</span> prints the settings in effect.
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

// ------------------------------------------------------------------ rows (Rows, Row and Tag)

function Rows({ items, focus, dev }: { items: SettingRow[]; focus: string | null; dev: boolean }) {
  return (
    <Card className={GLASS} bodyClass="p-0">
      <ul className="divide-y">
        {items.map((s) => (
          <Row key={s.key} s={s} focus={focus === s.key} dev={dev} />
        ))}
      </ul>
    </Card>
  );
}

function Row({ s, focus, dev }: { s: SettingRow; focus: boolean; dev: boolean }) {
  const [info, setInfo] = useState(false);
  const shown = info || dev;
  const differs = changed(s);
  return (
    <li id={`setting-${s.key}`} className={cn("@container px-4 py-2.5 transition-shadow", focus && "ring-ring/40 rounded-lg ring-2")}>
      <div className="flex flex-col gap-2 @xl:flex-row @xl:items-center @xl:gap-4">
        <div className="min-w-0 flex-1">
          <p className="flex items-center gap-2">
            <span className="text-[13.5px] font-medium">{s.label}</span>
            {differs && (
              <span
                title={`Changed from the default, ${show(s.default)}`}
                aria-label="Changed from the default"
                className="size-1.5 rounded-full bg-[var(--brand-amber)] shadow-[0_0_8px_var(--brand-amber)]"
              />
            )}
            {s.tags?.map((t) => (
              <Tag key={t}>{t}</Tag>
            ))}
            {!s.live && <Tag className="text-muted-foreground">default</Tag>}
            {dev && <span className="text-muted-foreground truncate font-mono text-[11px]">{s.key}</span>}
          </p>
          <p className="text-muted-foreground truncate text-[12.5px]" title={s.help}>
            {s.help}
          </p>
        </div>
        <div className="flex shrink-0 items-center gap-1.5">
          <div className={cn(s.kind !== "bool" && "min-w-0 flex-1 @xl:w-64 @xl:flex-none")}>
            <Control s={s} />
          </div>
          <button
            type="button"
            aria-label={`About ${s.label}`}
            aria-expanded={shown}
            onClick={() => setInfo(!info)}
            className={cn("text-muted-foreground hover:text-foreground rounded p-1", info && "text-foreground")}
          >
            <Info className="size-4" />
          </button>
        </div>
      </div>
      {shown && (
        <div className="bg-muted/50 mt-2 rounded-md px-3 py-2 text-[12px]">
          <p className="text-muted-foreground">{s.help}</p>
          <p className="text-muted-foreground mt-1 font-mono text-[11px]">
            {s.key} · default {show(s.default)}
            {s.options ? ` · one of ${s.options.join(", ")}` : ""}
          </p>
          <p className="text-muted-foreground mt-1">Used by: {s.used_by.join(", ")}</p>
          <p className="text-muted-foreground mt-1">
            {s.live
              ? "As the running gateway reports it (GET /v1/base/info)."
              : "Not read live: the gateway does not report this yet, so this is the default. `ahto config` prints the value in effect."}
          </p>
          <p className="text-muted-foreground mt-1">
            Change it:{" "}
            {s.change ? (
              s.change
            ) : (
              <>
                set <span className="font-mono text-[11px]">{s.key}</span> in the config YAML or <span className="font-mono text-[11px]">{s.env}</span>
              </>
            )}
            , then restart the gateway.
          </p>
        </div>
      )}
    </li>
  );
}

/** The value, read only, in the look of the shell's controls: a switch, or a field dimmed while it is the default. */
function Control({ s }: { s: SettingRow }) {
  if (s.kind === "bool") return <Switch on={s.value === true} label={s.label} />;
  return (
    <input
      readOnly
      value={show(s.value)}
      aria-label={s.label}
      title={show(s.value)}
      className={cn(FIELD, "font-mono text-[12.5px]", !s.live && "text-muted-foreground")}
    />
  );
}

const Tag = ({ children, className }: { children: ReactNode; className?: string }) => (
  <span className={cn("rounded border px-1 font-mono text-[10.5px] leading-4", className)}>{children}</span>
);
