// Settings: every ahto setting in one place, searchable. The layout (2026-11-23): the command-bar search through every pane, the "Needs attention" strip, the
// panes on the left (one scrolling row on a phone), rows of label, help and control, the Info panel per
// setting, the file view and one amber dot for a changed value. The class strings follow the SDK frame.
//
// What differs: the rows here only show. Each is a row of GET /v1/settings (value, default, source, live or restart,
// locked_reason) with the page's label and help (settings-data.ts); the amber dot marks one that differs from its
// default. The file view is the same list as YAML. A public server hides its listen address and lake directory. The one pane that writes is Agents and connections (views/agents-pane.tsx,
// RFC 0016), through the settings API (GET and POST /v1/settings, RFC 0011).
import { cn } from "@inorbithr/ui/frame/cn";
import { Bot, CircleAlert, Database, FileCode, Info, Layers, Minus, Monitor, Network, Plus, Search, SlidersHorizontal, X } from "lucide-react";
import { type ComponentType, type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import type { Gateway } from "../api.ts";
import { listSettings, type Setting } from "../agents-settings.ts";
import { SIMPLE_MODE, setDevMode, useDevMode } from "../devmode.ts";
import { READ_ONLY, RPC, serverText, useLoad } from "../api.ts";
import { bytesText, plural } from "../format.ts";
import { type RepoLake, totalsOf } from "../lake-data.ts";
import { useNow } from "../pages.tsx";
import { setSyncSchedule } from "../source.ts";
import { syncOf, untilText } from "../sync.ts";
import { NeedsYou } from "../needs-you.tsx";
import { type Need, useAllowed, useNotifications, usePublic } from "../notifications.tsx";
import { Card, Dot, FIELD, GLASS, KeyHint, PICKED, PageHead, Pill, Seg, Switch, outlineButton } from "../parts.tsx";
import { ALL, EXTRA, type Pane, type PaneId, HIDDEN, type SettingRow, differs, isBool, known, matchesQuery, hiddenKeys, rowsFor, show, valueText, yamlOf } from "../settings-data.ts";
import { PICK_KEY } from "../agents.ts";
import { HOME_KEYS } from "../home-layout.ts";
import { PINS_KEY } from "../pins.ts";
import { THEME_KEY, setTheme, useTheme } from "../theme.ts";
import { CODE_KEY, CODE_THEMES, CODE_THEME_LABEL, LEADING_RANGE, SIZE_RANGE, codeBoxStyle, resetCodePrefs, setCodePrefs, useCodePrefs, type CodeTheme } from "../code-prefs.ts";
import { codeLines } from "../code-highlight.ts";
import { Pieces, useLanguage } from "../code.tsx";
import { AboutCard, AboutSystem } from "./about.tsx";
import { AgentsPane } from "./agents-pane.tsx";
import { IntervalSelect, openAdd, TOOK_KEY, useLake } from "./lake.tsx";
import { shortName } from "./workbench.tsx";

/** What Reset layout clears: the keys devmode.ts, theme.ts, code-prefs.ts, pins.ts, home-layout.ts, agents.ts, views/workbench.tsx and the lake's preloader write. */
const KEYS = ["ahto.devmode", THEME_KEY, CODE_KEY, "ahto.workbench.inspector", TOOK_KEY, PINS_KEY, PICK_KEY, ...HOME_KEYS];
/** Keys the old sidebar wrote (removed 2026-11-24); Reset still clears them. */
const OLD_KEYS = ["ahto.nav.v1", "ahto.sidebar"];

const ICONS: Record<PaneId, ComponentType<{ className?: string }>> = {
  lake: Layers,
  agents: Bot,
  interface: Monitor,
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

/** "mode" was a pane of its own until 2026-12-08; its switch is under Appearance now, so an old link still lands. */
const paneOf = (v: string | null | undefined): PaneId | null => ALL.find((p) => p.id === (v === "mode" ? "interface" : v))?.id ?? null;
/** The pane a need belongs to, for the warn dot in the pane list. */
const needPane = (n: Need): PaneId => (n.id.startsWith("backend:") ? "backends" : "gateway");

export function SettingsPage({ pane }: { pane: string }) {
  const [q, setQ] = useState("");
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
  const list = useLoad(listSettings, "settings-page");
  const rows = useMemo(() => rowsFor(list.data ?? null, publicState), [list.data, publicState]);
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
  const live = rows.filter((s) => s.apply === "live").length;

  return (
    <div className="mx-auto w-full max-w-6xl px-6 py-6">
      <PageHead
        eyebrow="System · settings"
        title="Settings"
        lede="Every setting in one place, searchable. Each says what it does and its default. Most are read only here: set them in the config YAML or an AHTO_ variable, then restart the gateway. Agents and connections are changed here."
        aside={
          <span className="text-muted-foreground flex items-center gap-2 font-mono text-[11.5px] tabular-nums">
            <Dot tone={gateway.error ? "warn" : "running"} className={cn(!gateway.error && "animate-pulse")} />
            {gateway.error && !info ? "not answering" : `${rows.length} settings · ${live} apply live · ${info?.environment ?? "…"}`}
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
            placeholder="Search settings or keys"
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
            <CircleAlert className="text-warning size-4" /> The gateway is not answering, so no row has a value. Start it with `ahto serve`, then reload the page.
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
                const edited = mine.some(differs);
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
                  {(!needle || !items.length) && <PaneExtra id={p.id} dev={dev} list={list.data?.settings ?? []} pub={publicState} g={gateway.data} error={gateway.error} />}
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

/** `stack`: on a phone the control goes under the text instead of beside it (a control too wide for half the row). */
function LiveRow({ label, desc, children, stack }: { label: string; desc?: ReactNode; children?: ReactNode; stack?: boolean }) {
  return (
    <li className={cn("flex gap-4 px-4 py-2.5", stack ? "flex-col items-start sm:flex-row sm:items-center" : "items-center")}>
      <div className="min-w-0 flex-1">
        <div className="text-[13.5px] font-medium">{label}</div>
        {desc ? <div className="text-muted-foreground text-[12.5px] text-pretty">{desc}</div> : null}
      </div>
      {children != null ? <div className={cn("flex shrink-0 items-center justify-end gap-3", stack ? "sm:max-w-[min(24rem,50%)]" : "max-w-[min(24rem,50%)]")}>{children}</div> : null}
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
function PaneExtra({ id, dev, list, pub, g, error }: { id: PaneId; dev: boolean; list: Setting[]; pub: boolean | null; g: Gateway | null; error: string | null }) {
  if (id === "lake") return <LakePane />;
  if (id === "agents") return <AgentsPane info={g?.info ?? null} />;
  if (id === "interface") return <InterfacePane dev={dev} />;
  if (id === "developer") return <DeveloperPane list={list} pub={pub} />;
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
function LakePane() {
  const lake = useLake();
  const t = lake.data ? totalsOf(lake.data) : null;
  return (
    <>
      {liveCard(
        <>
          <LiveRow label="Name" desc="What the lake is called.">
            <Value>Local lake</Value>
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
        <LiveRow stack label="Theme" desc="Light, dark, or as this Mac is set.">
          <Seg value={theme} options={[["light", "Light"], ["dark", "Dark"], ["system", "System"]]} onChange={setTheme} label="Theme" />
        </LiveRow>,
      )}
      <Eyebrow>Code view</Eyebrow>
      {liveCard(
        <>
          <LiveRow label="Syntax highlighting" desc="The colours of code in the file view.">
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
          </LiveRow>
          <LiveRow label="Code font size" desc="In pixels.">
            <Stepper value={cp.size} label="code font size" text={`${cp.size}px`} range={SIZE_RANGE} onChange={(size) => setCodePrefs({ size })} />
          </LiveRow>
          <LiveRow label="Code line height" desc="Space between lines.">
            <Stepper value={cp.leading} label="code line height" text={cp.leading.toFixed(1)} range={LEADING_RANGE} onChange={(leading) => setCodePrefs({ leading })} />
          </LiveRow>
          <LiveRow label="Wrap long lines" desc="Off scrolls sideways. A file of over 3,000 lines always scrolls sideways.">
            <Switch on={cp.wrap} label="Wrap long lines" onChange={(wrap) => setCodePrefs({ wrap })} />
          </LiveRow>
          <LiveRow label="Line numbers" desc="Show them beside code. Without them a line is picked from the address.">
            <Switch on={cp.numbers} label="Line numbers" onChange={(numbers) => setCodePrefs({ numbers })} />
          </LiveRow>
        </>,
      )}
      <Eyebrow>Developer</Eyebrow>
      {liveCard(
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
  const moved = differs(s);
  return (
    <li id={`setting-${s.key}`} className={cn("@container px-4 py-2.5 transition-shadow", focus && "ring-ring/40 rounded-lg ring-2")}>
      <div className="flex flex-col gap-2 @xl:flex-row @xl:items-center @xl:gap-4">
        <div className="min-w-0 flex-1">
          <p className="flex items-center gap-2">
            <span className="text-[13.5px] font-medium">{s.label}</span>
            {moved && (
              <span
                title={`Changed from the default, ${show(s.default_value)}`}
                aria-label="Changed from the default"
                className="size-1.5 rounded-full bg-[var(--brand-amber)] shadow-[0_0_8px_var(--brand-amber)]"
              />
            )}
            {s.hidden ? !s.wait && <Tag className="text-muted-foreground">hidden</Tag> : known(s) && s.source === "default" && <Tag className="text-muted-foreground">default</Tag>}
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
            {s.key}
            {s.hidden ? "" : ` · default ${show(s.default_value)}`}
            {s.options ? ` · one of ${s.options.join(", ")}` : ""}
          </p>
          <p className="text-muted-foreground mt-1">
            {s.hidden
              ? `${HIDDEN}: the gateway does not report it here.`
              : known(s)
                ? `As the gateway reports it (GET /v1/settings), from ${s.source}. ${s.apply === "live" ? "A change applies at once." : "A change needs a restart."}`
                : "The gateway has not answered, so there is no value."}
          </p>
          <p className="text-muted-foreground mt-1">
            {s.locked_reason ? (
              <>Locked: {s.locked_reason}.</>
            ) : (
              <>
                Change it: set <span className="font-mono text-[11px]">{s.key}</span> in the config YAML
                {s.env && (
                  <>
                    {" "}
                    or <span className="font-mono text-[11px]">{s.env}</span>
                  </>
                )}
                , then {s.apply === "live" ? "it applies at once" : "restart the gateway"}.
              </>
            )}
          </p>
        </div>
      )}
    </li>
  );
}

/** The value, read only, in the look of the shell's controls: a switch, or a field dimmed while it is the default. */
function Control({ s }: { s: SettingRow }) {
  if (isBool(s) && !s.hidden) return <Switch on={s.value === "true"} label={s.label} />;
  const text = valueText(s);
  return (
    <input
      readOnly
      value={text}
      aria-label={s.label}
      title={text}
      className={cn(FIELD, "font-mono text-[12.5px]", (s.hidden || s.source === "default" || !known(s)) && "text-muted-foreground")}
    />
  );
}

const Tag = ({ children, className }: { children: ReactNode; className?: string }) => (
  <span className={cn("rounded border px-1 font-mono text-[10.5px] leading-4", className)}>{children}</span>
);
