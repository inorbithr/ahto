// The sidebar's look. Copied from eye (ui/app/src/sidebar.tsx, 2026-11-23), which copied it from the
// InOrbit Mac app (iohr-mac-preview src/components/sidebar.tsx, shell.tsx and fixit.tsx, 2026-11-11).
// Changed for ahto: only the top card's icon (the ahto mark instead of eye's). Class strings are kept as
// they are there so the three look the same. The sdk's @inorbithr/ui has no sidebar rows yet.
import { cn } from "@inorbithr/ui/frame/cn";
import { ChevronDown, ChevronRight, Ellipsis, Pin, Search } from "lucide-react";
import type { DragEvent, KeyboardEvent, MouseEvent, ReactNode, Ref } from "react";
import { AhtoMark } from "./brand.tsx";
import { initials } from "./format.ts";

const card =
  "@container hover:bg-sidebar-accent ring-sidebar-ring flex h-12 w-full items-center gap-2.5 rounded-lg px-2 text-left outline-none transition-colors focus-visible:ring-2 active:scale-[0.99]";

/** The top card (the Mac's team switcher): what this is and where it points. */
export function ContextCard(p: { rail: boolean; name: string; line: string; href: string; title?: string }) {
  return (
    <a href={p.href} title={p.title ?? p.name} className={cn(card, p.rail && "justify-center px-0")}>
      <span className="bg-foreground text-background flex size-8 shrink-0 items-center justify-center rounded-lg">
        <AhtoMark className="size-4" />
      </span>
      {p.rail ? null : (
        <span className="grid min-w-0 flex-1 leading-tight">
          <span className="truncate text-sm font-medium">{p.name}</span>
          <span className="text-muted-foreground flex min-w-0 items-center gap-1 font-mono text-[10.5px] lowercase">
            <span className="truncate">{p.line}</span>
          </span>
        </span>
      )}
    </a>
  );
}

/** "Filter the list"; ⌘K focuses it, Escape clears it. */
export function Filter(p: { value: string; onChange: (v: string) => void; inputRef?: Ref<HTMLInputElement> }) {
  return (
    <div className="flex items-center gap-1 px-2 pb-1">
      <label className="text-muted-foreground focus-within:ring-sidebar-ring flex h-8 min-w-0 flex-1 items-center gap-2 rounded-md border px-2 text-[13px] focus-within:ring-2">
        <Search className="size-3.5 shrink-0" />
        <input
          ref={p.inputRef}
          value={p.value}
          onChange={(e) => p.onChange(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Escape") p.onChange("");
          }}
          placeholder="Filter the list"
          aria-label="Filter the list"
          className="text-foreground placeholder:text-muted-foreground min-w-0 flex-1 bg-transparent outline-none"
        />
        <kbd className="font-mono text-[10px]">⌘K</kbd>
      </label>
    </div>
  );
}

/** ArrowUp and ArrowDown move between the rows (and from the filter to the first row). */
export function moveFocus(e: KeyboardEvent<HTMLElement>) {
  if ((e.key !== "ArrowDown" && e.key !== "ArrowUp") || e.altKey || e.defaultPrevented) return;
  const rows = [...e.currentTarget.querySelectorAll<HTMLElement>("[data-row]")];
  if (!rows.length) return;
  const at = rows.indexOf(document.activeElement as HTMLElement);
  const next = e.key === "ArrowDown" ? (at < 0 ? 0 : Math.min(at + 1, rows.length - 1)) : at <= 0 ? -1 : at - 1;
  if (next < 0) return;
  e.preventDefault();
  rows[next].focus();
}

/** A section's mono, uppercase header: pinned, or one that opens and closes. */
export function SectionHeader(p: { name: string; count?: number; pinned?: boolean; open?: boolean; onToggle?: () => void }) {
  const cls =
    "text-muted-foreground hover:text-foreground ring-sidebar-ring flex h-6 min-w-0 flex-1 items-center gap-1 rounded px-1.5 text-left font-mono text-[10px] tracking-[0.12em] uppercase outline-none focus-visible:ring-2";
  const inner = (
    <>
      {p.pinned ? <Pin className="size-3 shrink-0" /> : p.open ? <ChevronDown className="size-3 shrink-0" /> : <ChevronRight className="size-3 shrink-0" />}
      <span className="truncate">{p.name}</span>
      {p.count != null ? <span className="ml-auto tabular-nums">{p.count}</span> : null}
    </>
  );
  return (
    <div className="flex items-center">
      {p.onToggle ? (
        <button type="button" onClick={p.onToggle} aria-expanded={p.open} className={cls}>
          {inner}
        </button>
      ) : (
        <div className={cls}>{inner}</div>
      )}
    </div>
  );
}

export type RowProps = {
  href: string;
  icon: ReactNode;
  label: string;
  active: boolean;
  rail: boolean;
  /** A second, quieter line ("polled 3 min ago"). */
  status?: string;
  badge?: number | string;
  /** The badge counts something live: green, with a pulse. */
  live?: boolean;
  /** A health dot at the end. */
  dot?: "ok" | "warn" | "idle";
  title?: string;
  /** Rows that can be reordered: drag, ⌥↑ ⌥↓, and a menu on right-click, ⋯, ContextMenu or ⇧F10. */
  order?: RowOrder;
};

/** Reordering, as in the Mac sidebar: the drop line sits over the row's edge, so nothing shifts while dragging. */
export type RowOrder = {
  /** The page's id, on the row as data-nav, so the keyboard can follow a row that moved. */
  id: string;
  dragging: boolean;
  mark: "top" | "bottom" | null;
  /** False while the list is filtered: the order you see is not the whole order. */
  draggable: boolean;
  onDragStart: (e: DragEvent) => void;
  onDragEnd: () => void;
  /** `upper`: the pointer is over the row's top half, so the drop goes before it. */
  onOver: (e: DragEvent, upper: boolean) => void;
  onDrop: (e: DragEvent) => void;
  onKeyMove: (delta: -1 | 1) => void;
  onMenu: (at: { x: number; y: number }, trigger: HTMLElement) => void;
};

/** The keys every reorderable row answers: ⌥↑ ⌥↓ move it, ContextMenu and ⇧F10 open its menu. */
function orderKeys(o: RowOrder | undefined, e: KeyboardEvent<HTMLElement>) {
  if (!o) return;
  if (e.altKey && (e.key === "ArrowUp" || e.key === "ArrowDown")) {
    e.preventDefault();
    o.onKeyMove(e.key === "ArrowUp" ? -1 : 1);
  } else if (e.key === "ContextMenu" || (e.shiftKey && e.key === "F10")) {
    e.preventDefault();
    const r = e.currentTarget.getBoundingClientRect();
    o.onMenu({ x: r.left + 24, y: r.bottom }, e.currentTarget);
  }
}

const menuAt = (o: RowOrder | undefined) =>
  o
    ? (e: MouseEvent<HTMLElement>) => {
        e.preventDefault();
        o.onMenu({ x: e.clientX, y: e.clientY }, e.currentTarget);
      }
    : undefined;

/** One sidebar row; in the rail, an icon button. */
export function Row(p: RowProps) {
  if (p.rail)
    return (
      <a
        href={p.href}
        data-row
        aria-label={p.label}
        title={p.title ?? p.label}
        aria-current={p.active ? "page" : undefined}
        data-nav={p.order?.id}
        onContextMenu={menuAt(p.order)}
        onKeyDown={(e) => orderKeys(p.order, e)}
        className={cn(
          "ring-sidebar-ring text-muted-foreground hover:bg-sidebar-accent hover:text-foreground relative mx-auto flex size-10 shrink-0 items-center justify-center rounded-lg outline-none transition-colors focus-visible:ring-2 [&>svg]:size-[18px]",
          p.active && "bg-sidebar-accent text-foreground",
        )}
      >
        {p.icon}
        {p.live ? <span className="bg-success absolute top-2 right-2 size-1.5 animate-pulse rounded-full" /> : null}
      </a>
    );
  const o = p.order;
  return (
    <li
      data-nav={o?.id}
      className={cn("group/r relative", o?.dragging && "opacity-40")}
      draggable={o?.draggable || undefined}
      onDragStart={o?.onDragStart}
      onDragEnd={o?.onDragEnd}
      onDragOver={o ? (e) => { const r = e.currentTarget.getBoundingClientRect(); o.onOver(e, e.clientY < r.top + r.height / 2); } : undefined}
      onDrop={o?.onDrop}
      onContextMenu={menuAt(o)}
    >
      {o?.mark ? <span aria-hidden className={cn("bg-primary pointer-events-none absolute right-1 left-1 z-10 h-0.5 rounded-full", o.mark === "top" ? "-top-px" : "-bottom-px")} /> : null}
      <a
        href={p.href}
        data-row
        title={p.title}
        aria-current={p.active ? "page" : undefined}
        draggable={o ? false : undefined}
        onKeyDown={(e) => orderKeys(o, e)}
        className={cn(
          "ring-sidebar-ring flex min-h-7 w-full items-center gap-2 rounded-md px-2 py-0.5 text-left text-[13px] outline-none transition-colors focus-visible:ring-2",
          p.active ? "bg-sidebar-accent text-sidebar-accent-foreground font-medium" : "hover:bg-sidebar-accent/70",
        )}
      >
        <span className="flex size-4 shrink-0 items-center justify-center [&>svg]:size-3.5">{p.icon}</span>
        <span className="min-w-0 flex-1">
          <span className="block truncate">{p.label}</span>
          {p.status ? <span className="text-muted-foreground block truncate text-[11px] leading-4 font-normal">{p.status}</span> : null}
        </span>
        <span className={cn("flex shrink-0 items-center gap-1.5 transition-[margin]", o && "group-focus-within/r:mr-5 group-hover/r:mr-5")}>
        {p.badge != null ? (
          <span
            className={cn(
              "flex h-4 min-w-4 items-center justify-center gap-1 rounded-full px-1 font-mono text-[10px] tabular-nums",
              p.live ? "text-success" : "bg-foreground text-background",
            )}
          >
            {p.live ? <span className="bg-success size-1.5 animate-pulse rounded-full" /> : null}
            {p.badge}
          </span>
        ) : p.live ? (
          <span className="bg-success size-1.5 animate-pulse rounded-full" />
        ) : null}
        {p.dot ? (
          <span
            className={cn(
              "size-1.5 shrink-0 rounded-full",
              p.dot === "ok" ? "bg-success" : p.dot === "warn" ? "bg-warning" : "bg-muted-foreground/40",
            )}
          />
        ) : null}
        </span>
      </a>
      {o ? (
        <button
          type="button"
          tabIndex={-1}
          aria-label={`Options for ${p.label}`}
          onClick={(e) => {
            const r = e.currentTarget.getBoundingClientRect();
            o.onMenu({ x: r.left, y: r.bottom + 4 }, e.currentTarget);
          }}
          className="text-muted-foreground hover:text-foreground absolute top-1 right-1 flex size-5 items-center justify-center rounded opacity-0 outline-none group-focus-within/r:opacity-100 group-hover/r:opacity-100"
        >
          <Ellipsis className="size-3.5" />
        </button>
      ) : null}
    </li>
  );
}

const footerButton =
  "text-muted-foreground hover:bg-sidebar-accent/70 hover:text-foreground ring-sidebar-ring flex items-center gap-2 rounded-md text-[13px] outline-none focus-visible:ring-2 aria-[current=page]:bg-sidebar-accent aria-[current=page]:text-sidebar-accent-foreground [&>svg]:size-4 [&>svg]:shrink-0";

/** The footer's button row (the Mac's Settings | Help). */
export function FooterButtons(p: { rail: boolean; items: { href: string; label: string; icon: ReactNode; active: boolean }[] }) {
  return (
    <div className={cn("flex gap-1 pb-1", p.rail && "flex-col items-center")}>
      {p.items.map((i) => (
        <a
          key={i.href}
          href={i.href}
          title={i.label}
          aria-current={i.active ? "page" : undefined}
          className={cn(footerButton, p.rail ? "size-9 justify-center" : "h-8 flex-1 px-2")}
        >
          {i.icon}
          {p.rail ? null : i.label}
        </a>
      ))}
    </div>
  );
}

/** A state shown the way the Mac shows "developer mode": icon, mono label, knob. It reads, it does not switch. */
export function StatusSwitch(p: { rail: boolean; on: boolean; icon: ReactNode; label: string; title?: string }) {
  return (
    <div
      role="status"
      title={p.title ?? p.label}
      className={cn("mb-1 flex h-8 w-full items-center gap-2.5 rounded-md text-[12px] [&>svg]:size-4 [&>svg]:shrink-0", p.rail ? "justify-center" : "px-2")}
    >
      {p.icon}
      {p.rail ? null : (
        <>
          <span className="text-muted-foreground min-w-0 flex-1 truncate text-left font-mono lowercase">{p.label}</span>
          <span
            className={cn(
              "flex h-4 w-7 shrink-0 items-center rounded-full border px-0.5 transition-colors",
              p.on ? "bg-foreground border-transparent" : "bg-muted",
            )}
          >
            <span className={cn("size-3 rounded-full transition-transform", p.on ? "bg-background translate-x-3" : "bg-muted-foreground")} />
          </span>
        </>
      )}
    </div>
  );
}

/** The person at the bottom (the Mac's user menu, without the menu). */
export function UserCard(p: { rail: boolean; name: string; line: string; title?: string }) {
  return (
    <div title={p.title ?? `${p.name}\n${p.line}`} className={cn(card, "hover:bg-transparent active:scale-100", p.rail && "justify-center px-0")}>
      <span className="bg-foreground text-background flex size-8 shrink-0 items-center justify-center rounded-full text-[11px] font-semibold tracking-wide" data-personal>
        {initials(p.name)}
      </span>
      {p.rail ? null : (
        <span className="grid min-w-0 flex-1 text-left text-sm leading-tight">
          <span className="truncate font-medium" data-personal>{p.name}</span>
          <span className="text-muted-foreground truncate text-xs" data-personal>{p.line}</span>
        </span>
      )}
    </div>
  );
}
