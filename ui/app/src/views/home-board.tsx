// Home's tabs and the boards under them (atlas/studies/0033-a-home-page-built-on-what-ahto-has.md): Command
// center, Fleet, and Security and health, each a board of the boxes views/home-panels.tsx defines. Organise
// mode lets a person drag a box by its grip (mouse, touch, or the arrow keys on the grip), hide it, set a
// panel's width on wide screens, and pick the tab Home opens on; home-layout.ts keeps all of it per tab in
// this browser.
import { cn } from "@inorbithr/ui/frame/cn";
import { ArrowDown, ArrowUp, Check, EyeOff, GripVertical, MoveHorizontal, PanelRight, Plus, RotateCcw, Shuffle, Star, X } from "lucide-react";
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent, type PointerEvent as ReactPointerEvent, type ReactNode } from "react";
import { RPC } from "../api.ts";
import {
  moved,
  readDefaultView,
  readLayout,
  resetLayout,
  SPAN_NAME,
  SPAN_SHORT,
  SPANS,
  spanOf,
  stepped,
  toggledHidden,
  viewToShow,
  VIEWS,
  withinGroup,
  withSpan,
  writeDefaultView,
  writeLayout,
  type Layout,
  type Span,
  type View,
} from "../home-layout.ts";
import { lakeLine, totalsOf, type RepoLake } from "../lake-data.ts";
import { localStore } from "../local.ts";
import { ReadOnly, useAllowed, useNotifications } from "../notifications.tsx";
import { EYEBROW, ScrollStrip, Switch } from "../parts.tsx";
import { BOARDS, BOXES, DocsCallout, INTRO, type BoxKind } from "./home-panels.tsx";
import { BTN, BTN_PRI, LakeLoading, openAdd } from "./lake.tsx";

/** The width menu, behind the Organise button: its code (agent-picker.tsx) loads when it is first opened. */
const ListPopover = lazy(() => import("./agent-picker.tsx").then((m) => ({ default: m.ListPopover })));

const ITEM = "relative min-w-0 @container";
const IB = "text-muted-foreground hover:text-foreground hover:bg-accent ring-ring grid size-6 shrink-0 place-items-center rounded-full outline-none focus-visible:ring-2";
const COL: Record<Span, string> = { 4: "lg:col-span-4", 5: "lg:col-span-5", 6: "lg:col-span-6", 7: "lg:col-span-7", 8: "lg:col-span-8", 12: "lg:col-span-12" };
const GROUP_NAME: Record<BoxKind, string> = { top: "the top of the page", kpi: "the key numbers", panel: "the panels" };

/** The tabs' names where a phone has no room for the whole ones. */
const SHORT: Record<View, string> = { command: "Command", fleet: "Fleet", health: "Health" };

const kindOf = (id: string): BoxKind => BOXES[id]?.kind ?? "panel";
const titleOf = (id: string) => BOXES[id]?.title ?? id;
const viewName = (v: View) => VIEWS.find((x) => x.id === v)?.label ?? v;

/** The box being dragged: which, in which list (the page or the panels list), and where the pointer holds it. */
type Drag = { id: string; list: "page" | "sheet"; dx: number; dy: number; x: number; y: number; w: number; h: number };

/** Home with a lake in it: the heading, the tabs, and the tab's board. */
/** Home. `early`: only the repository list is known (`listedLake`), so the search card shows and the boxes that
 *  need the repositories' reads wait behind the lake's loading card, which follows each read. */
export function HomeBoard({ repos, early = false }: { repos: RepoLake[]; early?: boolean }) {
  const st = useMemo(() => localStore(), []);
  const [view, setView] = useState<View>(() => viewToShow(location.hash, st));
  const [home, setHome] = useState<View>(() => readDefaultView(st));
  const [organising, setOrganising] = useState(false);
  const [sheet, setSheet] = useState(false);

  useEffect(() => {
    const on = () => setView(viewToShow(location.hash, st));
    addEventListener("hashchange", on);
    return () => removeEventListener("hashchange", on);
  }, [st]);

  const pickHome = (v: View) => {
    writeDefaultView(st, v);
    setHome(v);
  };
  const done = () => {
    setOrganising(false);
    setSheet(false);
  };

  return (
    <div className={cn("w-full", sheet && "lg:pr-[380px]")}>
      <div className="mx-auto flex w-full max-w-7xl flex-col gap-4 px-6 py-7 max-sm:px-4 max-sm:py-5">
        <Heading repos={repos} view={view} early={early} />
        <DocsCallout />
        <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
          <Tabs view={view} home={home} />
          {view === home ? (
            <span className="text-muted-foreground inline-flex items-center gap-1.5 text-[12.5px]">
              <Star aria-hidden className="size-3.5 fill-[var(--brand-amber)] text-[var(--brand-amber)]" /> Opens by default
            </span>
          ) : (
            <button type="button" onClick={() => pickHome(view)} className="text-muted-foreground hover:text-foreground text-[12.5px] underline underline-offset-2">
              Set as default
            </button>
          )}
          <span className="flex-1" />
          <AddButton />
          <button
            type="button"
            aria-pressed={organising}
            onClick={() => (organising ? done() : setOrganising(true))}
            className={organising ? BTN_PRI : BTN}
          >
            {organising ? <Check /> : <Shuffle />} {organising ? "Done organising" : "Organise"}
          </button>
        </div>
        <Board key={view} repos={repos} early={early} view={view} home={home} pickHome={pickHome} organising={organising} sheet={sheet} setSheet={setSheet} done={done} />
      </div>
    </div>
  );
}

function Heading({ repos, view, early }: { repos: RepoLake[]; view: View; early: boolean }) {
  // "This machine" only where the gateway is this machine's own (GetInfoResponse.local); the demo is a server.
  const local = useNotifications().gateway.data?.info?.local !== false;
  const line = early ? "" : lakeLine(totalsOf(repos));
  return (
    <div className="min-w-0">
      <div className={EYEBROW}>Local lake · kept {local ? "on this machine" : "on this server"}</div>
      <h1 className="mt-1 text-[24px] font-semibold tracking-[-0.01em]">Home</h1>
      <p className="text-muted-foreground mt-1 text-[13.5px]">{INTRO[view]}</p>
      {line ? <p className="text-muted-foreground mt-1 text-[12.5px]">{line}</p> : null}
    </div>
  );
}

function AddButton() {
  const canAdd = useAllowed(RPC.addRepository);
  return (
    <ReadOnly off={!canAdd}>
      <button type="button" disabled={!canAdd} onClick={() => openAdd()} className={cn(BTN, "max-sm:hidden")}>
        <Plus /> Add repository
      </button>
    </ReadOnly>
  );
}

/** The three tabs; the default one wears a star. Each is a link, so #command, #fleet and #health open it. */
function Tabs({ view, home }: { view: View; home: View }) {
  const go = (v: View) => {
    location.hash = VIEWS.find((x) => x.id === v)!.hash;
  };
  const onKey = (e: KeyboardEvent) => {
    const i = VIEWS.findIndex((x) => x.id === view);
    const j = e.key === "ArrowRight" ? i + 1 : e.key === "ArrowLeft" ? i - 1 : e.key === "Home" ? 0 : e.key === "End" ? VIEWS.length - 1 : -2;
    if (j === -2) return;
    e.preventDefault();
    const next = VIEWS[(j + VIEWS.length) % VIEWS.length];
    go(next.id);
    requestAnimationFrame(() => document.getElementById(`home-tab-${next.id}`)?.focus());
  };
  return (
    <ScrollStrip role="tablist" aria-label="Home layouts" onKeyDown={onKey} keep='[aria-selected="true"]' active={view} className="bg-muted/40 inline-flex max-w-full shrink-0 rounded-lg border p-0.5">
      {VIEWS.map((v) => {
        const on = v.id === view;
        return (
          <button
            key={v.id}
            id={`home-tab-${v.id}`}
            type="button"
            role="tab"
            aria-selected={on}
            aria-controls="home-board"
            tabIndex={on ? 0 : -1}
            onClick={() => go(v.id)}
            className={cn(
              "inline-flex h-7 items-center gap-1.5 rounded-md px-3 text-[12.5px] whitespace-nowrap outline-none focus-visible:ring-2 ring-ring",
              on ? "bg-background text-foreground shadow-xs" : "text-muted-foreground hover:text-foreground",
            )}
          >
            <span className="max-sm:hidden">{v.label}</span>
            <span className="sm:hidden">{SHORT[v.id]}</span>
            {v.id === home ? <Star aria-label="opens by default" className="size-3 fill-[var(--brand-amber)] text-[var(--brand-amber)]" /> : null}
          </button>
        );
      })}
    </ScrollStrip>
  );
}

/** One tab's board, and in Organise mode its chrome, its drag and its panels list. */
function Board({
  repos,
  early,
  view,
  home,
  pickHome,
  organising,
  sheet,
  setSheet,
  done,
}: {
  repos: RepoLake[];
  early: boolean;
  view: View;
  home: View;
  pickHome: (v: View) => void;
  organising: boolean;
  sheet: boolean;
  setSheet: (on: boolean) => void;
  done: () => void;
}) {
  const st = useMemo(() => localStore(), []);
  const board = BOARDS[view];
  const [layout, setLayout] = useState<Layout>(() => readLayout(st, view, board));
  const [said, setSaid] = useState("");
  const [drag, setDrag] = useState<Drag | null>(null);
  const [widthOf, setWidthOf] = useState<string | null>(null);
  const widthAnchor = useRef<HTMLElement | null>(null);
  const now = useRef(layout);
  now.current = layout;

  const say = (text: string) => setSaid((s) => (s === text ? `${text} ` : text));
  const save = useCallback(
    (l: Layout) => {
      setLayout(l);
      writeLayout(st, view, l);
    },
    [st, view],
  );

  const groupOf = (k: BoxKind) => layout.order.filter((id) => kindOf(id) === k);
  const shown = (k: BoxKind) => groupOf(k).filter((id) => !layout.hidden.includes(id));
  const where = (l: Layout, id: string) => {
    const g = l.order.filter((x) => kindOf(x) === kindOf(id) && !l.hidden.includes(x));
    return `position ${g.indexOf(id) + 1} of ${g.length} in ${GROUP_NAME[kindOf(id)]}`;
  };

  /** One step up or down among the shown boxes of its group (the grip's arrows and the ↑ ↓ buttons). */
  const step = (id: string, dir: -1 | 1, all = false) => {
    const l = now.current;
    const order = withinGroup(l.order, (x) => kindOf(x) === kindOf(id), (g) => stepped(g, all ? [] : l.hidden, id, dir));
    const next = { ...l, order };
    save(next);
    say(`Moved ${titleOf(id)} to ${where(next, id)}.`);
  };
  const hide = (id: string) => {
    const next = toggledHidden(now.current, id);
    save(next);
    say(next.hidden.includes(id) ? `${titleOf(id)} hidden. The panels list shows it again.` : `${titleOf(id)} shown.`);
  };
  const reset = () => {
    resetLayout(st, view);
    setLayout(readLayout(st, view, board));
    say(`${viewName(view)} is back to its default layout.`);
  };

  // ── Pointer drag ───────────────────────────────────────────────────────────────────────────────────────
  const held = useRef<{ before: Layout; box: HTMLElement; last: number; id: string } | null>(null);

  const place = (x: number, y: number) => {
    const h = held.current;
    if (!h) return;
    const list = h.box.parentElement;
    if (!list) return;
    let best: { id: string; before: boolean; d: number } | null = null;
    for (const el of list.querySelectorAll<HTMLElement>(":scope > [data-box]")) {
      const id = el.dataset.box!;
      if (id === h.id) continue;
      const r = el.getBoundingClientRect();
      const cx = r.left + r.width / 2;
      const cy = r.top + r.height / 2;
      const d = Math.hypot(x - cx, y - cy);
      if (best && d >= best.d) continue;
      // Above the box, or on its row and left of its middle: before it. Otherwise after.
      const before = y < r.top + r.height * 0.25 || (y <= r.bottom - r.height * 0.25 && x < cx);
      best = { id, before, d };
    }
    if (!best) return;
    const target = best;
    const l = now.current;
    const order = withinGroup(l.order, (z) => kindOf(z) === kindOf(h.id), (g) => {
      const rest = g.filter((z) => z !== h.id);
      return moved(g, h.id, rest.indexOf(target.id) + (target.before ? 0 : 1));
    });
    if (order.some((z, i) => z !== l.order[i])) setLayout({ ...l, order });
  };

  const end = (how: "drop" | "cancel") => {
    const h = held.current;
    if (!h) return;
    held.current = null;
    document.body.classList.remove("home-dragging");
    setDrag(null);
    if (how === "cancel") {
      setLayout(h.before);
      say("Move cancelled.");
    } else {
      save(now.current);
      say(`Dropped ${titleOf(h.id)} at ${where(now.current, h.id)}.`);
    }
    // Give the grip its focus back once it is in its new place.
    requestAnimationFrame(() => h.box.querySelector<HTMLElement>("[data-grip]")?.focus({ preventScroll: true }));
  };

  useEffect(() => {
    if (!drag) return;
    const scroller = document.querySelector("main");
    const move = (e: PointerEvent) => {
      setDrag((d) => (d ? { ...d, x: e.clientX, y: e.clientY } : d));
      // Near the top or bottom edge, scroll the page so a box can travel past the screen.
      if (scroller && drag.list === "page") {
        if (e.clientY < 72) scroller.scrollBy(0, -14);
        else if (e.clientY > innerHeight - 56) scroller.scrollBy(0, 14);
      }
      const h = held.current;
      if (h && e.timeStamp - h.last > 70) {
        h.last = e.timeStamp;
        place(e.clientX, e.clientY);
      }
    };
    const up = () => end("drop");
    const cancel = () => end("cancel");
    const key = (e: globalThis.KeyboardEvent) => {
      if (e.key !== "Escape") return;
      e.preventDefault();
      e.stopPropagation();
      end("cancel");
    };
    addEventListener("pointermove", move);
    addEventListener("pointerup", up);
    addEventListener("pointercancel", cancel);
    addEventListener("keydown", key, true);
    return () => {
      removeEventListener("pointermove", move);
      removeEventListener("pointerup", up);
      removeEventListener("pointercancel", cancel);
      removeEventListener("keydown", key, true);
    };
    // The listeners are set once per drag; they read the latest layout through refs.
  }, [drag?.id, drag?.list]);

  const grab = (e: ReactPointerEvent<HTMLElement>, id: string, list: Drag["list"]) => {
    if (e.pointerType === "mouse" && e.button !== 0) return;
    const box = e.currentTarget.closest<HTMLElement>("[data-box]");
    if (!box) return;
    e.preventDefault();
    const r = box.getBoundingClientRect();
    held.current = { before: now.current, box, last: 0, id };
    document.body.classList.add("home-dragging");
    setDrag({ id, list, dx: e.clientX - r.left, dy: e.clientY - r.top, x: e.clientX, y: e.clientY, w: r.width, h: r.height });
    say(`Picked up ${titleOf(id)}. Move the pointer to place it, Escape to cancel.`);
  };

  const gripKeys = (e: KeyboardEvent, id: string, all = false) => {
    const dir = e.key === "ArrowUp" || e.key === "ArrowLeft" ? -1 : e.key === "ArrowDown" || e.key === "ArrowRight" ? 1 : 0;
    if (!dir) return;
    e.preventDefault();
    step(id, dir, all);
  };

  /** The dragged box itself, lifted out of the page under the pointer; a dashed gap holds its place. */
  const lifted = (id: string, list: Drag["list"]) =>
    drag && drag.id === id && drag.list === list
      ? { position: "fixed" as const, left: drag.x - drag.dx, top: drag.y - drag.dy, width: drag.w, height: drag.h, zIndex: 60, pointerEvents: "none" as const }
      : undefined;
  const gap = (id: string, list: Drag["list"], className: string) =>
    drag && drag.id === id && drag.list === list ? <div key="gap" aria-hidden className={cn(className, "home-ph")} style={{ height: drag.h }} /> : null;

  // ── The page ───────────────────────────────────────────────────────────────────────────────────────────

  const box = (id: string) => {
    const def = BOXES[id];
    if (!def) return null;
    const { Body, kind, title } = def;
    if (early && kind !== "top") return null; // its numbers need the repositories' reads
    const span = spanOf(layout, board, id);
    const cls = cn(ITEM, kind === "panel" && COL[span]);
    const style = lifted(id, "page");
    return [
      gap(id, "page", cls),
      <div key={id} data-box={id} className={cn(cls, organising && "home-org", style && "home-lifted")} style={style}>
        {organising ? (
          <>
            <button type="button" onClick={() => hide(id)} aria-label={`Hide ${title}`} title={`Hide ${title}`} className={cn(IB, "bg-popover absolute -top-2.5 -left-2.5 z-10 border shadow-md")}>
              <EyeOff className="size-3.5" />
            </button>
            {kind !== "top" ? (
              <div className="bg-popover absolute -top-3.5 right-3 z-10 flex items-center gap-0.5 rounded-full border p-0.5 shadow-md">
                <button
                  type="button"
                  data-grip
                  aria-label={`Move ${title}`}
                  aria-roledescription="drag handle"
                  aria-describedby="home-grip-help"
                  onPointerDown={(e) => grab(e, id, "page")}
                  onKeyDown={(e) => gripKeys(e, id)}
                  className={cn(IB, "cursor-grab touch-none")}
                >
                  <GripVertical className="size-3.5" />
                </button>
                <button type="button" onClick={() => step(id, -1)} aria-label={`Move ${title} up`} className={IB}>
                  <ArrowUp className="size-3.5" />
                </button>
                <button type="button" onClick={() => step(id, 1)} aria-label={`Move ${title} down`} className={IB}>
                  <ArrowDown className="size-3.5" />
                </button>
                {kind === "panel" ? (
                  <button
                    type="button"
                    aria-haspopup="listbox"
                    aria-expanded={widthOf === id}
                    aria-label={`Width of ${title}: ${SPAN_NAME[span]}`}
                    onClick={(e) => {
                      widthAnchor.current = e.currentTarget;
                      setWidthOf(widthOf === id ? null : id);
                    }}
                    className="text-muted-foreground hover:text-foreground hover:bg-accent ring-ring inline-flex h-6 shrink-0 items-center gap-1 rounded-full px-1.5 text-[11px] whitespace-nowrap outline-none focus-visible:ring-2 max-lg:hidden"
                  >
                    <MoveHorizontal className="size-3.5" />
                    {SPAN_SHORT[span]}
                  </button>
                ) : null}
              </div>
            ) : null}
          </>
        ) : null}
        <div inert={organising} className="h-full [&>*]:h-full">
          <Body repos={repos} />
        </div>
      </div>,
    ];
  };

  const empty = (what: string) => (
    <div className="text-muted-foreground flex flex-col items-center gap-2 rounded-xl border border-dashed px-4 py-8 text-center text-[13px]">
      {what}
      <button type="button" onClick={() => setSheet(true)} className="text-foreground underline underline-offset-2">
        Open the panels list
      </button>
    </div>
  );

  const hiddenCount = layout.hidden.length;
  const total = layout.order.length;

  return (
    <>
      <p id="home-grip-help" className="sr-only">
        Drag to move, or press the arrow keys to move one place.
      </p>
      <p aria-live="polite" className="sr-only">
        {said}
      </p>
      {organising ? (
        <div className="bg-muted/40 flex flex-wrap items-center gap-x-3 gap-y-2 rounded-lg border px-3 py-2 text-[12.5px]">
          <p className="text-muted-foreground min-w-0 flex-1 text-pretty">
            Organising your {viewName(view)}: drag a box by its grip, hide it with the eye, or set its width. Saved in this browser, for {viewName(view)} only.
          </p>
          {hiddenCount ? <span className="text-muted-foreground shrink-0">{hiddenCount} hidden</span> : null}
          <button type="button" aria-expanded={sheet} onClick={() => setSheet(!sheet)} className={cn(BTN, "h-7 shrink-0 px-2.5 text-[12px]")}>
            <PanelRight /> Panels list
          </button>
        </div>
      ) : null}

      <div id="home-board" role="tabpanel" aria-labelledby={`home-tab-${view}`} className={cn("flex flex-col gap-4", organising && "pt-2")}>
        {shown("top").length ? <div className="grid gap-4">{shown("top").flatMap(box)}</div> : null}
        {early ? <LakeLoading /> : null}
        {early ? null : shown("kpi").length ? (
          <div className={cn("grid grid-cols-2 gap-4 md:grid-cols-3 xl:grid-cols-6", organising && "gap-y-6")}>{shown("kpi").flatMap(box)}</div>
        ) : organising ? (
          empty("Every key number is hidden.")
        ) : null}
        {early ? null : shown("panel").length ? (
          <div className={cn("grid grid-cols-1 gap-4 lg:grid-cols-12", organising && "gap-y-6")}>{shown("panel").flatMap(box)}</div>
        ) : (
          empty("Every panel is hidden.")
        )}
      </div>

      {widthOf ? (
        <Suspense fallback={null}>
          <ListPopover
            open
            onClose={() => setWidthOf(null)}
            anchor={widthAnchor}
            label="Width on wide screens"
            value={widthOf ? String(spanOf(layout, board, widthOf)) : ""}
            options={SPANS.map((n) => ({
              id: String(n),
              label: SPAN_NAME[n],
              node: (
                <span className="flex min-w-0 flex-1 items-baseline justify-between gap-3">
                  <span>
                    {SPAN_NAME[n]}
                    {widthOf && board.spans[widthOf] === n ? <span className="text-muted-foreground"> · default</span> : null}
                  </span>
                  <span className="text-muted-foreground text-[11.5px]">{n} of 12 columns</span>
                </span>
              ),
            }))}
            onPick={(v) => {
              if (!widthOf) return;
              const n = Number(v) as Span;
              save(withSpan(now.current, widthOf, n));
              say(`${titleOf(widthOf)} is ${SPAN_NAME[n].toLowerCase()} on wide screens.`);
            }}
            width={260}
          />
        </Suspense>
      ) : null}

      {organising && sheet ? (
        <Sheet
          view={view}
          home={home}
          pickHome={pickHome}
          layout={layout}
          shown={total - hiddenCount}
          total={total}
          close={() => setSheet(false)}
          done={done}
          reset={reset}
          hide={hide}
          step={step}
          grab={grab}
          gripKeys={gripKeys}
          lifted={lifted}
          gap={gap}
          spanText={(id) => SPAN_SHORT[spanOf(layout, board, id)]}
          dragging={!!drag}
        />
      ) : null}
    </>
  );
}

/** The panels list: which tab Home opens on, and every box of this tab with its switch, in order. */
function Sheet({
  view,
  home,
  pickHome,
  layout,
  shown,
  total,
  close,
  done,
  reset,
  hide,
  step,
  grab,
  gripKeys,
  lifted,
  gap,
  spanText,
  dragging,
}: {
  view: View;
  home: View;
  pickHome: (v: View) => void;
  layout: Layout;
  shown: number;
  total: number;
  close: () => void;
  done: () => void;
  reset: () => void;
  hide: (id: string) => void;
  step: (id: string, dir: -1 | 1, all?: boolean) => void;
  grab: (e: ReactPointerEvent<HTMLElement>, id: string, list: Drag["list"]) => void;
  gripKeys: (e: KeyboardEvent, id: string, all?: boolean) => void;
  lifted: (id: string, list: Drag["list"]) => React.CSSProperties | undefined;
  gap: (id: string, list: Drag["list"], className: string) => ReactNode;
  spanText: (id: string) => string;
  dragging: boolean;
}) {
  const panel = useRef<HTMLElement>(null);
  useEffect(() => {
    const esc = (e: globalThis.KeyboardEvent) => e.key === "Escape" && !dragging && close();
    addEventListener("keydown", esc);
    return () => removeEventListener("keydown", esc);
  }, [close, dragging]);
  useEffect(() => {
    panel.current?.focus({ preventScroll: true });
  }, []);

  const ROW = "bg-background flex min-w-0 items-center gap-1.5 rounded-lg border py-1 pr-2 pl-1 shadow-xs";
  const row = (id: string) => {
    const off = layout.hidden.includes(id);
    const { title, kind } = BOXES[id];
    const style = lifted(id, "sheet");
    return [
      gap(id, "sheet", "rounded-lg"),
      <li key={id} data-box={id} className={cn(ROW, style && "home-lifted")} style={style}>
        {kind !== "top" ? (
          <button
            type="button"
            data-grip
            aria-label={`Move ${title}`}
            aria-roledescription="drag handle"
            aria-describedby="home-grip-help"
            onPointerDown={(e) => grab(e, id, "sheet")}
            onKeyDown={(e) => gripKeys(e, id, true)}
            className={cn(IB, "cursor-grab touch-none")}
          >
            <GripVertical className="size-3.5" />
          </button>
        ) : (
          <span className="w-1.5" />
        )}
        <span className={cn("min-w-0 flex-1 truncate text-[13px]", off && "text-muted-foreground line-through")}>{title}</span>
        {kind === "panel" ? <span className="text-muted-foreground shrink-0 text-[11.5px] max-lg:hidden">{spanText(id)}</span> : null}
        {kind !== "top" ? (
          <>
            <button type="button" onClick={() => step(id, -1, true)} aria-label={`Move ${title} up`} className={IB}>
              <ArrowUp className="size-3.5" />
            </button>
            <button type="button" onClick={() => step(id, 1, true)} aria-label={`Move ${title} down`} className={IB}>
              <ArrowDown className="size-3.5" />
            </button>
          </>
        ) : null}
        <Switch on={!off} label={`Show ${title}`} onChange={() => hide(id)} small />
      </li>,
    ];
  };
  const group = (k: BoxKind) => layout.order.filter((id) => BOXES[id]?.kind === k);
  const Group = ({ title, note, k }: { title: string; note?: string; k: BoxKind }) =>
    group(k).length ? (
      <section className="flex flex-col gap-1.5">
        <h3 className="text-[13px] font-semibold">{title}</h3>
        {note ? <p className="text-muted-foreground -mt-1 text-[12px]">{note}</p> : null}
        <ul className="flex flex-col gap-1.5">{group(k).flatMap(row)}</ul>
      </section>
    ) : null;

  return (
    <>
      <div aria-hidden onClick={close} className="fixed inset-0 z-40 bg-black/40 lg:hidden" />
      <aside
        ref={panel}
        tabIndex={-1}
        role="dialog"
        aria-label={`Organise ${viewName(view)}`}
        className="bg-card sheet-in fixed inset-y-0 right-0 z-50 flex w-full flex-col border-l shadow-2xl outline-none sm:w-[380px]"
      >
        <header className="flex items-start gap-3 border-b px-4 py-3.5">
          <div className="min-w-0 flex-1">
            <h2 className="text-[15px] font-semibold">Organise {viewName(view)}</h2>
            <p className="text-muted-foreground text-[12px]">
              {shown} of {total} shown · saved in this browser
            </p>
          </div>
          <button type="button" onClick={close} aria-label="Close the panels list" className={cn(IB, "size-7")}>
            <X className="size-4" />
          </button>
        </header>
        <div className="flex min-h-0 flex-1 flex-col gap-5 overflow-y-auto overscroll-contain px-4 py-4">
          <section className="flex flex-col gap-1.5">
            <h3 className="text-[13px] font-semibold">Open home on</h3>
            <p className="text-muted-foreground -mt-1 text-[12px]">Which option Home shows when you open it. A link to #command, #fleet or #health still opens that one.</p>
            <div role="radiogroup" aria-label="Open home on" className="flex flex-col">
              {VIEWS.map((v) => (
                <button
                  key={v.id}
                  type="button"
                  role="radio"
                  aria-checked={v.id === home}
                  onClick={() => pickHome(v.id)}
                  className={cn("hover:bg-accent flex items-center gap-2.5 rounded-lg px-2.5 py-2 text-left text-[13px]", v.id === home && "bg-muted")}
                >
                  <Star aria-hidden className={cn("size-4 shrink-0", v.id === home ? "fill-[var(--brand-amber)] text-[var(--brand-amber)]" : "text-muted-foreground")} />
                  <span className="flex-1">{v.label}</span>
                  {v.id === view ? <span className="text-muted-foreground text-[11.5px]">showing</span> : null}
                </button>
              ))}
            </div>
          </section>
          <Group title="Top of page" k="top" />
          <Group title="Key numbers" note="Six tiles across the top." k="kpi" />
          <Group title="Panels" note="Drag a row, or use its arrows. The page follows as you go." k="panel" />
        </div>
        <footer className="flex items-center justify-between gap-2 border-t px-4 py-3">
          <button type="button" onClick={reset} className={BTN}>
            <RotateCcw /> Reset to default
          </button>
          <button type="button" onClick={done} className={BTN_PRI}>
            Done organising
          </button>
        </footer>
      </aside>
    </>
  );
}
