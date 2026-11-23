// The sidebar's reorder state: the order (src/nav-layout.ts), drag and drop, the row menu and ⌘Z.
// Copied unchanged from eye (ui/app/src/nav.tsx, 2026-11-23). The behaviour is the Mac sidebar's
// (iohr-mac src/components/sidebar.tsx: touch, undo, rowMenu, the drop line), cut down for fixed sections.
import { openContextMenu } from "@inorbithr/ui/frame/context-menu";
import { group, heading, type MenuEntry } from "@inorbithr/ui/frame/context-menu-core";
import { useCallback, useEffect, useRef, useState, type DragEvent } from "react";
import { defaultNav, hide, isDefault, loadNav, moveBy, pin, placeAt, saveNav, SECTION_NAMES, SECTIONS, sectionOf, show, unpin, type Nav, type NavSpec, type SectionId } from "./nav-layout.ts";
import type { RowOrder } from "./sidebar.tsx";
import { localStore } from "./local.ts";

const UNDO_DEPTH = 20;
/** ⌘Z reaches back this far; an older change is not what you meant to undo. */
const UNDO_FOR_MS = 10 * 60_000;
const NOTE_MS = 4000;


type Over = { section: SectionId; before: string | null; mark: { id: string; edge: "top" | "bottom" } | null };

export function useNav(spec: NavSpec, title: (id: string) => string, locked: boolean) {
  const [nav, setNav] = useState<Nav>(() => loadNav(localStore(), spec));
  const cur = useRef(nav);
  cur.current = nav;
  const past = useRef<{ label: string; snap: Nav; at: number }[]>([]);
  const [note, setNote] = useState("");
  const [drag, setDrag] = useState<string | null>(null);
  const [over, setOver] = useState<Over | null>(null);

  const commit = useCallback((next: Nav) => {
    cur.current = next;
    setNav(next);
    saveNav(localStore(), next);
  }, []);

  /** One change: kept, saved, said, and one ⌘Z away. A change that changes nothing is dropped. */
  const act = useCallback(
    (label: string, f: (n: Nav) => Nav) => {
      const was = cur.current;
      const next = f(was);
      if (next === was) return;
      past.current = [...past.current, { label, snap: was, at: Date.now() }].slice(-UNDO_DEPTH);
      commit(next);
      setNote(`${label} · ⌘Z undoes`);
    },
    [commit],
  );

  const undo = useCallback(() => {
    const e = past.current.pop();
    if (!e) return false;
    commit(e.snap);
    setNote(`Undone: ${e.label}`);
    return true;
  }, [commit]);

  useEffect(() => {
    const on = (e: KeyboardEvent) => {
      if (e.defaultPrevented || !(e.metaKey || e.ctrlKey) || e.shiftKey || e.altKey || e.key.toLowerCase() !== "z") return;
      const t = e.target as HTMLElement | null;
      if (document.querySelector(".iohr-ctx") || t?.closest("input, textarea, select, [contenteditable=true]")) return;
      const last = past.current[past.current.length - 1];
      if (!last || Date.now() - last.at > UNDO_FOR_MS) return;
      e.preventDefault();
      undo();
    };
    addEventListener("keydown", on);
    return () => removeEventListener("keydown", on);
  }, [undo]);

  useEffect(() => {
    if (!note) return;
    const t = setTimeout(() => setNote(""), NOTE_MS);
    return () => clearTimeout(t);
  }, [note]);

  const endDrag = useCallback(() => {
    setDrag(null);
    setOver(null);
  }, []);

  const drop = (section: SectionId, before: string | null) => {
    const id = drag;
    endDrag();
    if (!id) return;
    act(section === "pinned" && sectionOf(cur.current, id) !== "pinned" ? `Pinned ${title(id)}` : `Moved ${title(id)}`, (n) => placeAt(n, id, section, before));
  };

  const menu = (id: string): MenuEntry[] => {
    const n = cur.current;
    const s = sectionOf(n, id);
    const name = title(id);
    const step = (d: -1 | 1) => moveBy(n, id, d) !== n;
    return group(
      [
        s === "pinned"
          ? { id: "unpin", label: "Unpin", icon: "unpin", run: () => act(`Unpinned ${name}`, (x) => unpin(x, id, spec)) }
          : { id: "pin", label: "Pin", icon: "pin", run: () => act(`Pinned ${name}`, (x) => pin(x, id)) },
      ],
      [
        { id: "up", label: "Move up", keys: "⌥↑", icon: "route", disabled: !step(-1), run: () => act(`Moved ${name} up`, (x) => moveBy(x, id, -1)) },
        { id: "down", label: "Move down", keys: "⌥↓", icon: "route", disabled: !step(1), run: () => act(`Moved ${name} down`, (x) => moveBy(x, id, 1)) },
        {
          id: "to",
          label: "Move to",
          icon: "layout",
          items: SECTIONS.filter((x) => x !== "pinned" && x !== s).map((x) => ({ id: `to:${x}`, label: SECTION_NAMES[x], run: () => act(`Moved ${name} to ${SECTION_NAMES[x]}`, (y) => placeAt(y, id, x, null)) })),
        },
      ],
      [{ id: "hide", label: "Hide", icon: "hide", run: () => act(`Hid ${name}`, (x) => hide(x, id)) }],
      n.hidden.length ? [heading("Hidden"), ...n.hidden.map((h) => ({ id: `show:${h}`, label: `Show ${title(h)}`, icon: "view", run: () => act(`${title(h)} is back`, (x) => show(x, h, spec)) }))] : null,
      [{ id: "reset", label: "Reset sidebar", icon: "undo", disabled: isDefault(n, spec) ? "Already as it came" : false, run: () => act("Sidebar reset", () => defaultNav(spec)) }],
    );
  };

  /** What a reorderable row needs; `section` is null in the rail, where rows open the menu but do not drag. */
  const rowOrder = (id: string, section: SectionId | null): RowOrder => ({
    id,
    dragging: drag === id,
    mark: section && over?.section === section && over.mark?.id === id ? over.mark.edge : null,
    draggable: !!section && !locked,
    onDragStart: (e: DragEvent) => {
      e.dataTransfer.effectAllowed = "move";
      e.dataTransfer.setData("text/plain", id);
      setDrag(id);
    },
    onDragEnd: endDrag,
    onOver: (e: DragEvent, upper: boolean) => {
      if (!drag || !section || drag === id) return;
      e.preventDefault();
      e.stopPropagation();
      e.dataTransfer.dropEffect = "move";
      const list = cur.current.order[section];
      const before = upper ? id : (list[list.indexOf(id) + 1] ?? null);
      if (over?.section !== section || over.before !== before || over.mark?.id !== id) setOver({ section, before, mark: { id, edge: upper ? "top" : "bottom" } });
    },
    onDrop: (e: DragEvent) => {
      if (!drag || !section) return;
      e.preventDefault();
      e.stopPropagation();
      drop(section, over?.section === section ? over.before : null);
    },
    onKeyMove: (delta) => {
      act(`Moved ${title(id)} ${delta < 0 ? "up" : "down"}`, (n) => moveBy(n, id, delta));
      // The row re-renders in its new place; keep the keyboard on it.
      requestAnimationFrame(() => document.querySelector<HTMLElement>(`[data-nav="${id}"] [data-row]`)?.focus());
    },
    onMenu: (at, trigger) => openContextMenu(at, menu(id), { label: title(id), trigger }),
  });

  /** A section's own drop zone: below its last row, or an empty section. */
  const sectionDrop = (section: SectionId) => ({
    onDragOver: (e: DragEvent) => {
      if (!drag) return;
      e.preventDefault();
      e.dataTransfer.dropEffect = "move";
      if (over?.section !== section || over.before !== null || over.mark) setOver({ section, before: null, mark: null });
    },
    onDrop: (e: DragEvent) => {
      if (!drag) return;
      e.preventDefault();
      drop(section, over?.section === section ? over.before : null);
    },
    /** The section lights up when the drop goes to its end. */
    target: !!drag && over?.section === section && !over.mark,
  });

  return { nav, note, dragging: drag, rowOrder, sectionDrop };
}
