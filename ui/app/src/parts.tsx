// Small pieces shared by the pages. Added 2026-11-23: EYEBROW,
// Pill, Switch, Note, PageHead, Card, PageBoundary, GLASS, FIELD, Dot and Facts, unchanged except that PageBoundary's
// button is a plain one (the sdk's Button is not used here).
import { cn } from "@inorbithr/ui/frame/cn";
import { Keys } from "@inorbithr/ui/frame/context-menu";
import { ArrowLeft, Check, Copy, TriangleAlert, X } from "lucide-react";
import { hintParts, initials, num, profileUrl, whenText } from "./format.ts";
import { splitCommitIds, sqlHref, withQuery } from "./code-route.ts";
import { aboutPerson } from "./search.ts";
import { isStaleBuild } from "./new-build.ts";
import type { MoreState } from "./paging.ts";
import { panelAt, type PanelAt } from "./hover-panel.ts";
import { cueName, cueSides } from "./scroll-cue.ts";
import { unserved, userError } from "./api.ts";
import { isInviteHash } from "./identity.ts";
import { createPortal } from "react-dom";
import { Component, useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore, type ComponentProps, type ElementType, type ErrorInfo, type PointerEvent as RPointerEvent, type ReactNode } from "react";

/** Whether a CSS media query matches now, kept current. `WIDE` is Tailwind's xl, where the workbench shows its
 *  inspector (views/workbench.tsx); a page whose actions live in the inspector shows it inline below that. */
export const WIDE = "(min-width: 80rem)";
export function useMedia(query: string) {
  return useSyncExternalStore(
    (on) => {
      const m = matchMedia(query);
      m.addEventListener("change", on);
      return () => m.removeEventListener("change", on);
    },
    () => matchMedia(query).matches,
  );
}

/** What was typed, `ms` after the typing stops (search boxes: one request per pause, not per key). */
export function useDebounced(text: string, ms = 200) {
  const [v, setV] = useState(text);
  useEffect(() => {
    const t = setTimeout(() => setV(text), ms);
    return () => clearTimeout(t);
  }, [text, ms]);
  return v;
}

/** An element's content size, kept current with a ResizeObserver. Give `ref` to the element; `el` is it once
 *  mounted (null before), so effects can attach to it. */
export function useSize<T extends Element = HTMLDivElement>() {
  const [el, setEl] = useState<T | null>(null);
  const [size, setSize] = useState({ w: 0, h: 0 });
  useEffect(() => {
    if (!el || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(([e]) => setSize({ w: e.contentRect.width, h: e.contentRect.height }));
    ro.observe(el);
    return () => ro.disconnect();
  }, [el]);
  return { ref: setEl, el, ...size };
}

/** Keeps the element `selector` finds inside the scrolling `box` in view along `axis`: when `key` changes, and when the
 *  box or its content changes size. Across, the element is centred; down, it sits a third of the way down. Once the
 *  person scrolls the box (wheel, touch, a press or a key in it), it stays where they put it until `key` changes.
 *  Returns the box's ref: the box is often drawn only once its content arrives, so its arrival runs this again. */
export function useKeepInView<T extends HTMLElement = HTMLDivElement>(selector: string, axis: "x" | "y", key: string) {
  const [b, setBox] = useState<T | null>(null);
  useEffect(() => {
    if (!b) return;
    let held = false;
    const fit = () => {
      const el = b.querySelector<HTMLElement>(selector);
      const size = axis === "y" ? b.clientHeight : b.clientWidth;
      if (held || !el || !size) return;
      const at = axis === "y" ? el.offsetTop : el.offsetLeft;
      const len = axis === "y" ? el.offsetHeight : el.offsetWidth;
      const pos = axis === "y" ? b.scrollTop : b.scrollLeft;
      if (at >= pos && at + len <= pos + size) return;
      const to = Math.max(0, axis === "y" ? at - size / 3 : at - (size - len) / 2);
      if (axis === "y") b.scrollTop = to;
      else b.scrollLeft = to;
    };
    const hold = () => {
      held = true;
    };
    const ways = ["wheel", "touchstart", "pointerdown", "keydown"] as const;
    for (const w of ways) b.addEventListener(w, hold, { passive: true });
    fit();
    const ro = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(fit);
    ro?.observe(b);
    // Sideways, the items themselves change width (a count arrives in a tab), and the box does not: watch each.
    if (ro) for (const c of axis === "x" ? [...b.children].slice(0, 64) : [b.firstElementChild]) c && ro.observe(c);
    return () => {
      ro?.disconnect();
      for (const w of ways) b.removeEventListener(w, hold);
    };
  }, [b, selector, axis, key]);
  return setBox;
}

/** A row or a table that scrolls sideways, with the one cue that it does (#1478): the edge that has more content past
 *  it fades out (`.scroll-cue` in styles.css, a mask, so it needs no colour and takes no click or Tab stop), and the
 *  fade goes when that edge is reached. It follows scrolling, a resize and a change of content. `keep` is a selector for
 *  the current tab or pane; it is kept in view (`useKeepInView`) on load and when `active` changes, so it is never the
 *  one that is hidden. Give it the scroller's own classes except the overflow; `as` is the element ("nav", "ul"). */
export function ScrollStrip<T extends ElementType = "div">({
  as,
  keep,
  active = "",
  className,
  children,
  ...rest
}: { as?: T; keep?: string; active?: string } & Omit<ComponentProps<T>, "as" | "keep" | "active">) {
  const Tag: ElementType = as ?? "div";
  const place = useKeepInView<HTMLElement>(keep ?? ":not(*)", "x", active);
  const [el, setEl] = useState<HTMLElement | null>(null);
  const ref = useCallback(
    (e: HTMLElement | null) => {
      place(e);
      setEl(e);
    },
    [place],
  );
  useEffect(() => {
    if (!el) return;
    const read = () => {
      const name = cueName(cueSides(el.scrollLeft, el.scrollWidth, el.clientWidth, getComputedStyle(el).direction === "rtl"));
      if (name) el.dataset.cue = name;
      else delete el.dataset.cue;
    };
    el.addEventListener("scroll", read, { passive: true });
    const ro = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(read);
    // The row's own size and each child's: a child that is added, removed or resized (a count arriving in a tab) moves
    // the edge. The effect keys on the element, not on `children` (a new object on every render of the parent, which
    // would subscribe again each time); a MutationObserver on the child list watches the children instead.
    const watch = () => {
      ro?.disconnect();
      ro?.observe(el);
      for (const c of el.children) ro?.observe(c);
      read();
    };
    watch();
    const mo = typeof MutationObserver === "undefined" ? null : new MutationObserver(watch);
    mo?.observe(el, { childList: true });
    return () => {
      el.removeEventListener("scroll", read);
      ro?.disconnect();
      mo?.disconnect();
    };
  }, [el]);
  return (
    <Tag ref={ref} className={cn("scroll-cue relative overflow-x-auto", className)} {...rest}>
      {children}
    </Tag>
  );
}

/** A popover's closing: a press outside the returned box, Escape, or moving to another page closes it. */
export function useDismiss<T extends HTMLElement = HTMLDivElement>(open: boolean, close: () => void) {
  const box = useRef<T>(null);
  useEffect(() => {
    if (!open) return;
    const away = (e: PointerEvent) => {
      if (!box.current?.contains(e.target as Node)) close();
    };
    const esc = (e: KeyboardEvent) => e.key === "Escape" && close();
    addEventListener("pointerdown", away);
    addEventListener("keydown", esc);
    addEventListener("hashchange", close);
    return () => {
      removeEventListener("pointerdown", away);
      removeEventListener("keydown", esc);
      removeEventListener("hashchange", close);
    };
  }, [open, close]);
  return box;
}

/**
 * A panel that opens on hover and pins on a click: the upkeep pill's "why" and the heat grid's month.
 * Give `box` to the element that holds the anchor(s) and the panel, `enter`/`leave` to its mouse pointer
 * events. The panel is fixed (an inspector's overflow cannot clip it) and opens on the side with more room
 * (`panelAt`), scrolling inside when it is taller; a scroll of the page or a resize closes it, and
 * so do a press outside `box`, Escape and moving to another page (`useDismiss`). A mouse opens it after
 * 120 ms and leaving closes it after 200 ms; while it is open on hover, entering another anchor moves it there
 * at once. Touch has no hover: a tap is the anchor's own click.
 */
export function useHoverPanel<T extends HTMLElement = HTMLDivElement>(width = 336, room = 380) {
  const [open, setOpen] = useState<false | "hover" | "pinned">(false);
  const [at, setAt] = useState<PanelAt | null>(null);
  const close = useCallback(() => setOpen(false), []);
  const box = useDismiss<T>(open !== false, close);
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  useEffect(() => () => clearTimeout(timer.current), []);
  useEffect(() => {
    if (!open) return;
    // Scrolling the page moves the anchor away from the fixed panel; scrolling a long panel itself does not.
    const scroll = (e: Event) => {
      if (!(e.target instanceof Element && e.target.classList.contains(PANEL_MARK))) close();
    };
    addEventListener("scroll", scroll, true);
    addEventListener("resize", close);
    return () => {
      removeEventListener("scroll", scroll, true);
      removeEventListener("resize", close);
    };
  }, [open, close]);
  /** Opens the panel at `anchor` (the box when none): an element, or a text range such as a name in code. */
  const show = (how: "hover" | "pinned", anchor?: { getBoundingClientRect(): DOMRect } | null) => {
    clearTimeout(timer.current);
    const r = (anchor ?? box.current)?.getBoundingClientRect();
    if (r) setAt(panelAt(r, width, room, innerWidth, innerHeight));
    setOpen(how);
  };
  const enter = (e: RPointerEvent, anchor?: Element) => {
    if (e.pointerType !== "mouse") return;
    clearTimeout(timer.current);
    if (!open) timer.current = setTimeout(() => show("hover", anchor), 120);
    else if (anchor && open === "hover") show("hover", anchor);
  };
  const leave = (e: RPointerEvent) => {
    if (e.pointerType !== "mouse") return;
    clearTimeout(timer.current);
    if (open !== "pinned") timer.current = setTimeout(close, 200);
  };
  const style = at ? { left: at.left, top: at.top, bottom: at.bottom, width: at.width, maxHeight: at.maxHeight } : undefined;
  return { open, box, show, close, enter, leave, style };
}

/** The class that marks a `useHoverPanel` panel, so a scroll inside it does not close it. */
const PANEL_MARK = "hover-panel";

/** The look of a `useHoverPanel` panel. */
export const HOVER_PANEL = `${PANEL_MARK} bg-background fixed z-50 overflow-y-auto overscroll-contain rounded-xl border p-3 text-left font-sans shadow-lg`;

/** The mono label above a panel or a table head. */
export const EYEBROW = "text-muted-foreground font-mono text-[10.5px] tracking-[0.12em] uppercase";

/** A row in a dropdown menu (the repository menu, the top bar's menu): an icon, then its words. */
export const MENU_ITEM =
  "hover:bg-accent focus-visible:bg-accent flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-[12.5px] outline-none [&>svg]:text-muted-foreground [&>svg]:size-3.5 [&>svg]:shrink-0";

/** An outlined small button, the look of the Mac's Button variant="outline" size="sm". */
export const outlineButton =
  "bg-background hover:bg-accent hover:text-accent-foreground ring-ring inline-flex h-8 items-center justify-center gap-1.5 whitespace-nowrap rounded-md border px-3 text-[13px] font-medium shadow-xs outline-none transition-colors focus-visible:ring-2 disabled:pointer-events-none disabled:opacity-50 [&>svg]:size-3.5";

/** A list's footer for the one pager (paging.ts): "Showing X of Y" when the total is known, the next page's
 *  button (`size` rows a page when known) and why the last page failed. Nothing when the list is all in. */
export function MoreFooter({ m, shown, total, size, unit = "" }: { m: MoreState; shown?: number; total?: number; size?: number; unit?: string }) {
  const counted = shown !== undefined && total !== undefined && total > shown;
  if (!m.next && !m.error && !counted) return null;
  const left = total !== undefined && shown !== undefined ? total - shown : undefined;
  const n = size !== undefined && left !== undefined && left > 0 ? Math.min(size, left) : size;
  return (
    <div className="flex flex-wrap items-center justify-center gap-x-3 gap-y-1.5 border-t px-3.5 py-2.5 text-[12.5px]">
      {counted ? (
        <span className="text-muted-foreground tabular-nums">
          Showing {shown.toLocaleString("en")} of {total.toLocaleString("en")}
          {unit ? ` ${unit}` : ""}
        </span>
      ) : null}
      {m.error ? <span className="text-destructive">Could not load more: {m.error}</span> : null}
      {m.next ? (
        <button type="button" disabled={m.busy} onClick={m.more} className={outlineButton}>
          {m.busy ? "Loading…" : n ? `Load ${n.toLocaleString("en")} more` : "Load more"}
        </button>
      ) : null}
    </div>
  );
}

/** The X in a panel's or a dialog's top-right corner: the workbench inspector's (views/workbench.tsx),
 *  the Repositories inspector's and the add dialog's (views/lake.tsx). `label` says what it closes. */
export function CloseButton({ onClick, label = "Close", title, disabled }: { onClick: () => void; label?: string; title?: string; disabled?: boolean }) {
  return (
    <button
      type="button"
      onClick={onClick}
      disabled={disabled}
      title={title}
      aria-label={label}
      className="text-muted-foreground hover:bg-accent hover:text-foreground flex size-7 shrink-0 items-center justify-center rounded-md transition-colors disabled:opacity-50"
    >
      <X className="size-4" />
    </button>
  );
}

/** The modal every dialog shares: a dimmed backdrop, a card with a title and a close button, Escape and a press
 *  on the backdrop close it (not while `busy`), and the card takes focus when it opens. The body is `children`.
 *  The add-function dialog (views/functions.tsx) and the Networks page's Create, Join and Finish dialogs use it. */
export function Dialog({ title, onClose, busy, wide, children }: { title: string; onClose: () => void; busy?: boolean; wide?: boolean; children: ReactNode }) {
  const card = useRef<HTMLDivElement>(null);
  // Focus once, on mount, and only when no child (an autoFocus field) took it. The latest `onClose` and `busy`
  // live in refs so a parent that re-renders (a poll, a reload) neither re-runs the effect nor steals focus.
  const live = useRef({ onClose, busy });
  live.current = { onClose, busy };
  useEffect(() => {
    if (!card.current?.contains(document.activeElement)) card.current?.focus();
    const esc = (e: KeyboardEvent) => e.key === "Escape" && !live.current.busy && live.current.onClose();
    addEventListener("keydown", esc);
    return () => removeEventListener("keydown", esc);
  }, []);
  return createPortal(
    <div
      className="fixed inset-0 z-50 flex items-start justify-center overflow-y-auto bg-black/50 px-4 pt-[10vh] pb-8 max-sm:pt-[4vh]"
      onPointerDown={(e) => e.target === e.currentTarget && !busy && onClose()}
    >
      <div
        ref={card}
        tabIndex={-1}
        role="dialog"
        aria-modal
        aria-label={title}
        className={cn("bg-card text-foreground w-full overflow-hidden rounded-[14px] border shadow-2xl outline-none", wide ? "max-w-[640px]" : "max-w-[560px]")}
      >
        <div className="flex items-center justify-between border-b px-5 py-3.5">
          <h2 className="text-[15px] font-semibold">{title}</h2>
          <CloseButton onClick={onClose} disabled={busy} />
        </div>
        {children}
      </div>
    </div>,
    document.body,
  );
}

/** An inspector's name in sentence case, one line: the Debugger's canvas head. */
export const INSPECTOR_TITLE = "min-w-0 truncate text-[13px] font-semibold";

/** The sticky head of a page's own inspector, the one a picked row opens (Repositories, Functions): its
 *  name and the X. Escape closes it too, unless a dialog or a text box has the key. `sentence` writes the
 *  name as the Debugger's canvas does (see `INSPECTOR_TITLE`); without `onClose` there is no X. */
export function InspectorHead({ title = "Inspector", onClose, sentence }: { title?: string; onClose?: () => void; sentence?: boolean }) {
  useEffect(() => {
    if (!onClose) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || e.defaultPrevented) return;
      const t = e.target as HTMLElement | null;
      if (t && (t.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName))) return;
      if (document.querySelector("[role=dialog][aria-modal]")) return;
      onClose();
    };
    addEventListener("keydown", onKey);
    return () => removeEventListener("keydown", onKey);
  }, [onClose]);
  return (
    <div className="bg-card sticky top-0 z-10 flex h-10 shrink-0 items-center justify-between border-b pr-2 pl-4">
      <span className={sentence ? INSPECTOR_TITLE : EYEBROW} title={sentence ? title : undefined}>
        {title}
      </span>
      {onClose && <CloseButton onClick={onClose} label={`Close the ${title.toLowerCase()}`} title="Close (Esc)" />}
    </div>
  );
}

/** The filled small button: white on the dark page, dark on the light one (the design's `.btn.pri`). */
export const primaryButton =
  "bg-foreground text-background hover:bg-foreground/90 inline-flex h-8 items-center justify-center gap-1.5 whitespace-nowrap rounded-md px-3 text-[13px] font-medium shadow-xs transition-colors disabled:pointer-events-none disabled:opacity-50 [&>svg]:size-3.5";

/** `square` is the workbench's badge (the design canvas's `.badge`: 20px tall, 6px corners). */
export function Pill({ children, tone = "muted", title, square }: { children: ReactNode; tone?: "muted" | "live" | "warn" | "bad" | "info"; title?: string; square?: boolean }) {
  return (
    <span
      title={title}
      className={cn(
        "inline-flex shrink-0 items-center gap-1 whitespace-nowrap border text-[11px] leading-4",
        square ? "h-5 rounded-md px-[7px]" : "rounded-full px-1.5 py-px",
        tone === "muted" && "text-muted-foreground",
        tone === "live" && "border-success/40 text-success",
        tone === "warn" && "border-warning/40 text-warning",
        tone === "bad" && "border-destructive/40 text-destructive",
        tone === "info" && "border-[var(--tone-blue)]/40 text-[var(--tone-blue)]",
      )}
    >
      {children}
    </span>
  );
}

/** The Mac's switch. Without onChange it is read-only, so a page that only shows a state can use it too. */
export function Switch({
  on,
  label,
  onChange,
  small,
}: {
  on: boolean;
  label: string;
  onChange?: (v: boolean) => void;
  /** The 36 by 24 track of Simple mode's Developer pill (24 px high: WCAG 2.5.8). */
  small?: boolean;
}) {
  const knob = (
    <span
      className={cn(
        "bg-background absolute top-0.5 rounded-full shadow transition-all",
        small ? "size-[18px]" : "size-5",
        small ? "top-[3px]" : "top-0.5",
        on ? (small ? "left-[15px]" : "left-[18px]") : small ? "left-[3px]" : "left-0.5",
      )}
    />
  );
  const cls = cn("relative inline-block shrink-0 rounded-full transition-colors", small ? "h-6 w-9" : "h-6 w-10", on ? "bg-foreground" : "bg-muted border");
  // No label: a picture of a switch inside a control that is the switch.
  if (!label)
    return (
      <span aria-hidden className={cls}>
        {knob}
      </span>
    );
  return onChange ? (
    <button type="button" role="switch" aria-checked={on} aria-label={label} onClick={() => onChange(!on)} className={cls}>
      {knob}
    </button>
  ) : (
    <span role="switch" aria-checked={on} aria-label={label} aria-readonly className={cls}>
      {knob}
    </span>
  );
}

/** A small switch with its words beside it, for a filter row; clicking the words flips it. `text` is the
 *  visible word when it should be shorter than the spoken `label`. */
export function SwitchField({ on, label, text, onChange }: { on: boolean; label: string; text?: string; onChange: (v: boolean) => void }) {
  return (
    <label className={cn("flex cursor-pointer items-center gap-2 text-[12px] whitespace-nowrap", on ? "text-foreground" : "text-muted-foreground hover:text-foreground")}>
      <Switch small on={on} label={label} onChange={onChange} />
      <span aria-hidden>{text ?? label}</span>
    </label>
  );
}

/** A glass panel on the canvas. */
export const GLASS = "bg-card/80! backdrop-blur-md shadow-sm";

/** The look of a text or number field. */
export const FIELD =
  "bg-background/70 focus-visible:ring-ring/50 h-8 w-full rounded-md border px-2.5 text-[13px] outline-none focus-visible:ring-[3px]";

const dot = {
  running: "bg-success animate-pulse",
  ok: "bg-success",
  warn: "bg-warning",
  bad: "bg-destructive",
  idle: "bg-muted-foreground/35",
  info: "bg-[var(--tone-blue)]",
} as const;
export type Tone = keyof typeof dot;

/** One state as a dot: running (pulses), ok, warn, bad, idle, info. */
export function Dot({ tone, className, title }: { tone: Tone; className?: string; title?: string }) {
  return <span aria-hidden={!title} title={title} className={cn("inline-block size-2 shrink-0 rounded-full", dot[tone], className)} />;
}

/** A label and its value, one per line in a card. Long values are cut to one line unless `wrap`.
 * Values are machine data in mono; `sans` is for a person's words. `keys` is for machine keys (span
 * attributes): a fixed 8rem column in mono, each key cut to one line with the whole of it in its title,
 * and values that wrap and keep their line breaks. */
export function Facts({ rows, wrap, sans, keys }: { rows: [string, ReactNode][]; wrap?: boolean; sans?: boolean; keys?: boolean }) {
  return (
    <dl className={cn("grid gap-y-1.5 text-[12.5px]", keys ? "grid-cols-[8rem_1fr] gap-x-3" : "grid-cols-[minmax(6rem,auto)_1fr] gap-x-4")}>
      {rows.map(([k, v], i) => (
        <div key={keys ? i : k} className="contents">
          <dt className={cn("text-muted-foreground", keys && "min-w-0 truncate font-mono text-[11.5px] leading-[18px]")} title={keys ? k : undefined}>
            {k}
          </dt>
          <dd
            className={cn(
              "min-w-0",
              sans ? "text-[13px]" : "font-mono text-[12px]",
              keys ? "leading-[18px] break-words whitespace-pre-wrap" : wrap ? "break-words" : "truncate",
            )}
          >
            {v}
          </dd>
        </div>
      ))}
    </dl>
  );
}

/** Copies `text` and says so for 1.5 s: the outlined button, as the Add dialogs use it (moved here from
 *  views/lake.tsx on 2026-11-24 so the Functions page shares it). `label` replaces "Copy". */
export function CopyButton({ text, label = "Copy", className }: { text: string; label?: string; className?: string }) {
  const [done, setDone] = useState(false);
  useEffect(() => {
    if (!done) return;
    const t = setTimeout(() => setDone(false), 1500);
    return () => clearTimeout(t);
  }, [done]);
  return (
    <button
      type="button"
      onClick={() => {
        void navigator.clipboard?.writeText(text).catch(() => undefined);
        setDone(true);
      }}
      className={cn(outlineButton, className)}
    >
      {done ? <Check /> : <Copy />}
      {done ? "Copied" : label}
    </button>
  );
}

/** The muted link with an arrow at the top of a detail page, back to its list ("Functions", "Agent runs"). It has the
 *  shared `hit` area (24 px to tap): every page puts it at the top of a column with a 12 px or larger gap, so the next
 *  target is 24 px or more from it. */
export function Back({ href, text }: { href: string; text: string }) {
  return (
    <a href={href} className="hit text-muted-foreground hover:text-foreground inline-flex items-center gap-1.5 text-[12.5px]">
      <ArrowLeft className="size-3.5" />
      {text}
    </a>
  );
}

/** A page's empty, loading or error line. */
export const Note = ({ children }: { children: ReactNode }) => <div className="text-muted-foreground px-4 py-10 text-center text-[13px]">{children}</div>;

/** A page's title block: a small eyebrow, the title, one line on what it is; `aside` sits right. */
export function PageHead({ eyebrow, title, lede, aside }: { eyebrow: string; title: ReactNode; lede: ReactNode; aside?: ReactNode }) {
  return (
    <div className="flex flex-wrap items-end justify-between gap-x-6 gap-y-3">
      <div className="min-w-[min(100%,14rem)] flex-1">
        <p className="text-muted-foreground font-mono text-[11px] tracking-[0.14em] uppercase">{eyebrow}</p>
        <h1 className="mt-1 flex items-center gap-2 text-[24px] leading-tight font-semibold tracking-[-0.02em]">{title}</h1>
        <p className="text-muted-foreground mt-1 max-w-2xl text-[13.5px] text-pretty">{lede}</p>
      </div>
      {aside ? <div className="flex min-w-0 flex-wrap items-center gap-2">{aside}</div> : null}
    </div>
  );
}

/** `bodyClass` replaces the body's default padding (`px-4 pb-3.5`): cn joins classes, it does not merge them. */
export function Card({
  title,
  description,
  aside,
  children,
  className,
  bodyClass,
}: {
  title?: ReactNode;
  description?: ReactNode;
  aside?: ReactNode;
  children: ReactNode;
  className?: string;
  bodyClass?: string;
}) {
  return (
    <section className={cn("bg-card text-card-foreground rounded-xl border shadow-xs", className)}>
      {title || aside ? (
        <header className="flex flex-wrap items-start justify-between gap-x-4 gap-y-2 px-4 pt-3.5 pb-2.5">
          {/* The aside drops under the title when both do not fit (phone width). */}
          <div className="min-w-0 flex-1 basis-48">
            {title ? <h2 className="text-[13.5px] font-medium">{title}</h2> : null}
            {description ? <p className="text-muted-foreground mt-0.5 text-[12.5px] text-pretty">{description}</p> : null}
          </div>
          {aside}
        </header>
      ) : null}
      <div className={cn(bodyClass ?? "px-4 pb-3.5", !title && !aside && "pt-3.5")}>{children}</div>
    </section>
  );
}

/** The workbench's dense panel, the design canvas's `.card` (v19, 2026-11-23): no shadow, the title and a
 *  short line about it on one baseline, the body flush so a table runs edge to edge. Card stays for the
 *  the older pages. `pad` puts the body's padding back for content that is not a table. */
export function Panel({
  title,
  description,
  aside,
  children,
  className,
  pad,
}: {
  title?: ReactNode;
  description?: ReactNode;
  aside?: ReactNode;
  children: ReactNode;
  className?: string;
  pad?: boolean;
}) {
  return (
    <section className={cn("bg-card text-card-foreground min-w-0 overflow-hidden rounded-xl border", className)}>
      {title ? (
        <header className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-0.5 px-3.5 pt-3 pb-1.5">
          <h2 className="text-[13px] font-semibold">{title}</h2>
          {description || aside ? (
            <div className="text-muted-foreground flex min-w-0 items-baseline gap-2 text-[12px]">
              {/* the title stays whole; when the note does not fit beside it, the note drops under it and wraps */}
              {description ? <span className="min-w-0">{description}</span> : null}
              {aside}
            </div>
          ) : null}
        </header>
      ) : null}
      <div className={cn(pad && "px-3.5 pt-1 pb-3", !title && pad && "pt-3")}>{children}</div>
    </section>
  );
}

/** Designed, not built yet: the design canvas's `.planned` mark. */
export const Planned = ({ children = "designed, not built", title }: { children?: ReactNode; title?: string }) => (
  <span title={title} className="text-muted-foreground/80 shrink-0 rounded-md border border-dashed px-1.5 py-px text-[10.5px] whitespace-nowrap">
    {children}
  </span>
);

/** A Panel's table, edge to edge: 30px heads in small caps, 34px rows with a rule above each. */
export const GRID = {
  table: "w-full border-collapse text-[12.5px]",
  th: "text-muted-foreground h-[30px] px-3 text-left text-[11px] font-semibold tracking-[0.06em] whitespace-nowrap uppercase first:pl-3.5 last:pr-3.5",
  td: "h-[34px] border-t px-3 whitespace-nowrap first:pl-3.5 last:pr-3.5",
  mono: "font-mono text-[12px]",
  /** A row whose cells stack two lines (a name over its detail): room above and below, so the lines read apart. */
  row2: "hover:bg-muted/30 [&>td]:py-2",
} as const;

/** Catches a page that throws while it draws, so one bad page shows what went wrong in place
 *  instead of blanking the whole app. Keyed by the page, so moving to another page starts it afresh; a new
 *  `at` (the address within a page) clears a caught error without remounting what still draws, so a
 *  workbench keeps its time bar, tree and scroll from one file to the next. */
export class PageBoundary extends Component<{ children: ReactNode; at?: string }, { err: Error | null }> {
  state: { err: Error | null } = { err: null };
  static getDerivedStateFromError(err: Error) {
    return { err };
  }
  componentDidUpdate(prev: { at?: string }) {
    if (prev.at !== this.props.at && this.state.err) this.setState({ err: null });
  }
  componentDidCatch(err: Error, info: ErrorInfo) {
    console.error("[ahto] page error", err.message, info.componentStack?.split("\n").slice(0, 4).join(" "));
  }
  render() {
    const { err } = this.state;
    if (!err) return this.props.children;
    return (
      <div className="mx-auto w-full max-w-xl px-6 py-10">
        {isStaleBuild(err) ? (
          <ErrorCard
            title="ahto was updated"
            text="A new version went out after this tab opened. Reload to get it; you stay on this page."
            action="Reload"
            onAction={() => location.reload()}
          />
        ) : (
          <ErrorCard
            title="This page hit an error"
            text="The rest of ahto still works. Try again, or open another page."
            detail={err.message}
            action="Try again"
            onAction={() => this.setState({ err: null })}
          />
        )}
      </div>
    );
  }
}

/** A line of text in which a full commit id shows as 12 characters (`shortRef`), the whole id in its title. */
export function IdText({ text }: { text: string }) {
  return splitCommitIds(text).map((w, i) =>
    w.id ? (
      <span key={i} className="font-mono" title={w.id}>
        {w.text}
      </span>
    ) : (
      w.text
    ),
  );
}

/** A failure as a card: a title, what to do (it wraps, and a full commit id in it shows as 12 characters with the whole id in a
 *  title), the raw text folded under Details with a copy button, and one action. Pages and reads that fail show this, so every failure in ahto looks the same. */
export function ErrorCard({
  title,
  text,
  detail,
  action,
  onAction,
  className,
}: {
  title: string;
  text: ReactNode;
  detail?: string;
  action?: string;
  onAction?: () => void;
  className?: string;
}) {
  return (
    <div role="alert" className={cn("border-border bg-card flex items-start gap-3 rounded-xl border p-5", className)}>
      <TriangleAlert className="mt-0.5 size-4 shrink-0 text-amber-600 dark:text-amber-400" aria-hidden />
      <div className="min-w-0 flex-1">
        <div className="text-foreground text-[14px] font-medium">{title}</div>
        <p className="text-muted-foreground mt-1 max-w-[70ch] text-[12.5px] leading-relaxed [overflow-wrap:anywhere]">
          {typeof text === "string" ? <IdText text={text} /> : text}
        </p>
        {detail ? (
          <details className="mt-3">
            <summary className="text-muted-foreground hover:text-foreground w-fit cursor-pointer text-[12px] select-none">Details</summary>
            <div className="relative mt-2">
              <pre className="bg-muted/50 text-muted-foreground max-h-60 overflow-auto rounded-md p-2.5 pr-20 font-mono text-[11px] leading-[1.55] break-words whitespace-pre-wrap">
                {detail}
              </pre>
              <CopyButton text={detail} className="absolute top-1.5 right-1.5" />
            </div>
          </details>
        ) : null}
        {action && onAction ? (
          <button type="button" className={cn(outlineButton, "mt-3")} onClick={onAction}>
            {action}
          </button>
        ) : null}
      </div>
    </div>
  );
}

/** A read that failed, the same on every page: what did not answer as the title, then one line (userError: the
 *  gateway's own line when a person can act on it, a short message when it is the gateway's trouble; the raw
 *  text never shows, it goes to console.debug), and Try again when the read can be repeated. A route this
 *  gateway does not serve (unserved) has nothing to try again: it needs a newer ahto. */
export function ReadFailed({ title, error, retry, className }: { title: string; error: unknown; retry?: () => void; className?: string }) {
  const none = unserved(error);
  const u = userError(error);
  if (u.detail) console.debug("[ahto] read failed:", u.detail);
  const text = none ? "This gateway does not serve it yet. Update ahto, then open the page again." : u.text;
  return <ErrorCard title={title} text={text} action={retry && !none ? "Try again" : undefined} onAction={retry} className={className} />;
}

/** Avatar tones, picked by name so a person keeps theirs everywhere. */
const PERSON_TONES = ["#3b82f6", "#ec4899", "#10b981", "#14b8a6", "#f97316", "#eab308", "#8b5cf6", "#64748b"];
export const personTone = (name: string) =>
  PERSON_TONES[[...name].reduce((h, ch) => (h * 31 + ch.charCodeAt(0)) >>> 0, 7) % PERSON_TONES.length];

export function Avatar({ name, size = 22 }: { name: string; size?: number }) {
  return (
    <span
      className="inline-flex shrink-0 items-center justify-center rounded-full font-semibold text-white"
      style={{ width: size, height: size, fontSize: size * 0.42, background: personTone(name) }}
      title={name}
    >
      {initials(name)}
    </span>
  );
}

/**
 * One commit in a list: the author's avatar, the subject as a link, and a meta line under it (a short id, a
 * `PersonName`, a date). The caller gives the row's own classes (`className`, `subjectClassName`, `metaClassName`),
 * since the lists differ in spacing and type size; `after` sits at the row's end (the id chip of the history).
 */
export function CommitRow({
  href,
  subject,
  author,
  size,
  title,
  className,
  subjectClassName,
  metaClassName,
  meta,
  after,
  "data-i": dataI,
  "data-k": dataK,
  "aria-setsize": setSize,
  "aria-posinset": posInSet,
}: {
  "data-i"?: number;
  "data-k"?: string;
  "aria-setsize"?: number;
  "aria-posinset"?: number;
  href: string;
  subject: ReactNode;
  author: string;
  size?: number;
  title?: string;
  className: string;
  subjectClassName: string;
  metaClassName: string;
  meta: ReactNode;
  after?: ReactNode;
}) {
  return (
    <li className={cn("flex", className)} data-i={dataI} data-k={dataK} aria-setsize={setSize} aria-posinset={posInSet}>
      <Avatar name={author} size={size} />
      <div className="min-w-0 flex-1">
        <a href={href} className={subjectClassName} title={title}>
          {subject}
        </a>
        <div className={cn("text-muted-foreground mt-2 flex min-w-0", metaClassName)}>{meta}</div>
      </div>
      {after}
    </li>
  );
}

/**
 * One commit in a narrow panel (the inspector's "Its life", the selection bar's Blame): a coloured dot, the subject
 * and a meta line, the two lines together one link to the commit. Not a `CommitRow`: no avatar, and the meta is text
 * inside the link, so a `PersonName` button cannot go in it. `meta` is the caller's text and its short id.
 */
export function CommitDotRow({ href, title, dot, subject, meta }: { href: string; title?: string; dot: string; subject: ReactNode; meta: ReactNode }) {
  return (
    <li className="grid grid-cols-[14px_1fr] gap-x-1.5">
      <span className="mt-[5px] size-2 rounded-full" style={{ background: dot }} />
      <a href={href} className="min-w-0 hover:underline" title={title}>
        <span className="block truncate text-[13px] font-medium">{subject}</span>
        <span className="text-muted-foreground block truncate text-[11.5px]">{meta}</span>
      </a>
    </li>
  );
}

/** What a person card can say about someone; every field but the name is optional. */
export type PersonFacts = { name: string; names?: string[]; profile?: { forge: string; login: string; url: string; bot?: boolean }; commits?: number; first?: number; last?: number };

const forgeName = (forge: string) => (forge === "gitlab" ? "GitLab" : "GitHub");
const day = (ms: number) => new Date(ms).toISOString().slice(0, 10);

/**
 * A person's name. Without `at` it is the name alone, linked to their GitHub or GitLab page when the lake knows the
 * account (`profileUrl`). With `at` (the repository the lake's questions open in) the name is a button: hovering
 * shows the person card and clicking pins it, with their commits, first and last commit, the account when there is
 * one, and the two questions the lake can answer about them (`aboutPerson`). An author git recorded with no name is
 * shown as such, and gets no questions: the lake asks by name.
 */
export function PersonName({ name, names, profile, className, at, commits, first, last, now = Date.now() }: PersonFacts & { className?: string; at?: string; now?: number }) {
  const url = profileUrl(profile);
  const nameless = !name.trim();
  const text = nameless ? (profile?.login ?? "no name in git") : name;
  const { open, box, show, close, enter, leave, style } = useHoverPanel<HTMLSpanElement>(296, 300);
  if (at === undefined)
    return url ? (
      <a href={url} target="_blank" rel="noreferrer noopener" className={cn("hover:text-foreground underline-offset-2 hover:underline", className)} title={`${profile!.login} on ${forgeName(profile!.forge)}`}>
        {text}
      </a>
    ) : (
      <span className={cn(nameless && !profile && "italic", className)}>{text}</span>
    );
  const questions = nameless ? [] : aboutPerson(name, names);
  const facts: [string, ReactNode][] = [];
  if (commits !== undefined) facts.push(["Commits", num(commits)]);
  if (first !== undefined) facts.push(["First commit", day(first)]);
  if (last !== undefined) facts.push(["Last commit", whenText(last, now)]);
  return (
    <span ref={box} className={cn("inline-flex min-w-0", className)} onPointerEnter={(e) => enter(e)} onPointerLeave={leave}>
      <button
        type="button"
        aria-haspopup="dialog"
        aria-expanded={open !== false}
        onClick={(e) => {
          e.stopPropagation();
          e.preventDefault();
          if (open === "pinned") close();
          else show("pinned");
        }}
        className={cn(
          "hit focus-visible:ring-ring/50 hover:text-foreground min-w-0 cursor-pointer truncate rounded-sm text-left underline-offset-2 outline-none hover:underline focus-visible:ring-[3px]",
          nameless && !profile && "text-muted-foreground italic",
        )}
      >
        {text}
      </button>
      {open && style ? (
        <div role="dialog" aria-label={nameless ? "An author with no name" : name} style={style} className={cn(HOVER_PANEL, "cursor-default whitespace-normal")} onClick={(e) => e.stopPropagation()}>
          <div className="flex items-center gap-2.5">
            <Avatar name={name} size={32} />
            <div className="min-w-0">
              <p className={cn("truncate text-[14px] font-semibold", nameless && "text-muted-foreground font-normal italic")}>{nameless ? "No name in git" : name}</p>
              {url ? (
                <a href={url} target="_blank" rel="noreferrer noopener" className="text-muted-foreground hover:text-foreground block truncate font-mono text-[11.5px] underline-offset-2 hover:underline">
                  {profile!.login} on {forgeName(profile!.forge)}
                  {profile!.bot ? " · bot" : ""} ↗
                </a>
              ) : (
                <p className="text-muted-foreground text-[11.5px]">No GitHub or GitLab account matched</p>
              )}
            </div>
          </div>
          {facts.length ? <div className="mt-3"><Facts rows={facts} /></div> : null}
          {questions.length ? (
            <div className="mt-3 border-t pt-2.5">
              <p className={EYEBROW}>Ask the lake</p>
              <ul className="mt-1.5 space-y-0.5">
                {questions.map((q) => (
                  <li key={q.key}>
                    <a href={sqlHref(at, q.sql)} onClick={close} className="hover:bg-accent -mx-1.5 block rounded-md px-1.5 py-1 text-[12.5px] leading-snug">
                      {q.label} <span className="text-muted-foreground">→</span>
                    </a>
                  </li>
                ))}
              </ul>
            </div>
          ) : nameless ? (
            <p className="text-muted-foreground mt-3 border-t pt-2.5 text-[12px] leading-snug">Git recorded these commits with no author name, so the lake cannot ask about them by name.</p>
          ) : null}
        </div>
      ) : null}
    </span>
  );
}

/** Fired after `useHashQuery().set` rewrites the address in place (replaceState fires no hashchange). */
const QUERY_EVENT = "ahto:query";

/** The page's query (`?tab=…&q=…&id=…`) and a way to change it. `push` adds a history entry (a tab, an opened
 *  advisory); without it a filter rewrites the address in place, so Back leaves the page rather than undoing
 *  each keystroke. */
export function useHashQuery() {
  const [hash, setHash] = useState(() => location.hash);
  useEffect(() => {
    const on = () => {
    if (!isInviteHash(location.hash)) setHash(location.hash);
  };
    addEventListener("hashchange", on);
    addEventListener(QUERY_EVENT, on);
    return () => {
      removeEventListener("hashchange", on);
      removeEventListener(QUERY_EVENT, on);
    };
  }, []);
  const set = useCallback((patch: Record<string, string | null>, push = false) => {
    const next = withQuery(location.hash, patch);
    if (next === location.hash) return;
    if (push) location.hash = next;
    else {
      history.replaceState(history.state, "", next);
      dispatchEvent(new Event(QUERY_EVENT));
    }
  }, []);
  const params = useMemo(() => new URLSearchParams(hash.split("?")[1] ?? ""), [hash]);
  return { hash, params, set };
}

/** One tab of a tab bar: the current one is underlined. The -1px margin lays the underline on the bar's
 *  bottom border. A tab in a row that scrolls (TabNav) goes without it: the row cannot show what hangs below
 *  it, and would offer a vertical scrollbar for that one pixel. */
export const tabClass = (on: boolean, inScroller = false) =>
  cn(
    !inScroller && "-mb-px",
    "inline-flex items-center gap-1.5 border-b-2 px-3.5 py-2.5 text-[13px] whitespace-nowrap transition-colors",
    on ? "border-foreground text-foreground font-medium" : "text-muted-foreground hover:text-foreground border-transparent",
  );

/** A bottom line drawn inside the box, so a tab's underline covers it and nothing hangs below a row that scrolls. */
export const TAB_LINE = "shadow-[inset_0_-1px_0_var(--border)]";

export type TabLink = { key: string; href: string; text: ReactNode; icon?: ReactNode; count?: number };

/** A row of tabs that are links, so the tab is in the address: Back, a reload and a shared link keep it. A
 *  narrow screen scrolls the row sideways, never up and down, with no scrollbar (a swipe or a focused tab
 *  scrolls it, as the other sideways rows do). `line={false}` leaves the bottom line to a
 *  parent that draws TAB_LINE across more than the tabs. */
export function TabNav({
  label,
  tabs,
  current,
  className,
  line = true,
}: {
  label: string;
  tabs: TabLink[];
  current: string;
  className?: string;
  line?: boolean;
}) {
  return (
    <ScrollStrip as="nav" aria-label={label} keep='[aria-current="page"]' active={current} className={cn("flex shrink-0 items-end gap-1 overflow-y-hidden [scrollbar-width:none]", line && TAB_LINE, className)}>
      {tabs.map((t) => (
        <a key={t.key} href={t.href} aria-current={t.key === current ? "page" : undefined} className={tabClass(t.key === current, true)}>
          {t.icon}
          {t.text}
          {t.count !== undefined ? <span className="text-muted-foreground font-mono text-[11.5px] font-normal tabular-nums">{num(t.count)}</span> : null}
        </a>
      ))}
    </ScrollStrip>
  );
}

/** A segmented control: the design's `.seg`. An option may say more in its `title` (and, when its text is
 *  short, in its accessible name) or be offered but `disabled`; `small` fits it in a line of small text. */
export function Seg<T extends string>({
  value,
  options,
  onChange,
  label,
  small = false,
}: {
  value: T;
  options: [T, string, { title?: string; disabled?: boolean }?][];
  onChange: (v: T) => void;
  label: string;
  small?: boolean;
}) {
  return (
    <div role="radiogroup" aria-label={label} className={cn("bg-muted/40 inline-flex max-w-full shrink-0 flex-wrap border", small ? "rounded-md p-px" : "rounded-lg p-0.5")}>
      {options.map(([v, text, more]) => (
        <button
          key={v}
          type="button"
          role="radio"
          aria-checked={value === v}
          aria-label={more?.title}
          title={more?.title}
          disabled={more?.disabled}
          onClick={() => onChange(v)}
          className={cn(
            "whitespace-nowrap transition-colors disabled:cursor-not-allowed disabled:opacity-40",
            small ? "h-6 min-w-6 rounded-[5px] px-1 font-mono text-[10.5px] font-medium" : "h-7 rounded-md px-3 text-[12.5px]",
            value === v ? "bg-background text-foreground shadow-xs" : "text-muted-foreground enabled:hover:text-foreground",
          )}
        >
          {text}
        </button>
      ))}
    </div>
  );
}

/** A picked toggle (a chip, a filter, a pill that is on): a soft blue tint rather than an inverted white
 *  block, which glares in the dark theme. Pair it with a border. */
export const PICKED = "border-[var(--tone-blue)]/40 bg-[var(--tone-blue)]/12 text-[var(--tone-blue)]";

/**
 * A written shortcut drawn the InOrbit way: keys as the SDK's keycaps (`Keys`, the context menu's caps: "⇧⌘Z" is
 * three caps), a mouse or trackpad gesture as a dashed pill, joining words ("or", "·") as quiet text. The whole hint
 * is read once by a screen reader, since the caps are hidden from it. `wide` shows it from sm up only (`cn` does not
 * merge classes, so a hidden one cannot come in through className). Every key hint in ahto goes through this.
 */
export function KeyHint({ combo, wide, className }: { combo: string; wide?: boolean; className?: string }) {
  return (
    <span className={cn(wide ? "hidden sm:inline-flex" : "inline-flex", "flex-wrap items-center gap-1 align-middle font-sans [&>span]:ml-0", className)}>
      {hintParts(combo).map((p, i) =>
        "keys" in p ? (
          <Keys key={i} keys={p.keys} />
        ) : "mouse" in p ? (
          <span key={i} aria-hidden className="text-muted-foreground grid h-[18px] place-items-center rounded-[5px] border border-dashed px-1.5 text-[11px] leading-none">
            {p.mouse}
          </span>
        ) : (
          <span key={i} aria-hidden className="text-muted-foreground/70 text-[11px]">
            {p.word}
          </span>
        ),
      )}
      <span className="sr-only">{combo}</span>
    </span>
  );
}
