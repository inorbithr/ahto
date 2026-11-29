// The repositories pinned to Home, kept in this browser (like the theme and the canvas), so pinning works on a
// read-only ahto too. Written for ahto on 2026-11-27 (owner: "not able to pin repositories here"). The store
// follows devmode.ts: one value, its listeners, a hook over useSyncExternalStore.
import { useSyncExternalStore } from "react";
import { localStore, writeSafe } from "./local.ts";

/** Where the pins are kept; Settings' Reset layout clears it. */
export const PINS_KEY = "ahto.pins";

/** The pins in `text` (a JSON list of repository names), in the order they were pinned; anything else is none. */
export function pinsOf(text: string | null | undefined): string[] {
  if (!text) return [];
  try {
    const v: unknown = JSON.parse(text);
    return Array.isArray(v) ? [...new Set(v.filter((x): x is string => typeof x === "string" && x !== ""))] : [];
  } catch {
    return [];
  }
}

/** `pins` with `repo` pinned (added last) or, when it was, let go. */
export function toggled(pins: readonly string[], repo: string): string[] {
  return pins.includes(repo) ? pins.filter((p) => p !== repo) : [...pins, repo];
}

/** The repositories Home shows: every pinned one first, in pin order, then the rest as they came until there
 *  are `fill` in all. A pin of a repository that is not in `all` (removed, or not listed yet) is left out. */
export function homeRepos<T extends { repo: string }>(all: readonly T[], pins: readonly string[], fill: number): T[] {
  const by = new Map(all.map((r) => [r.repo, r]));
  const pinned = pins.map((p) => by.get(p)).filter((r): r is T => !!r);
  const rest = all.filter((r) => !pins.includes(r.repo));
  return [...pinned, ...rest.slice(0, Math.max(0, fill - pinned.length))];
}

const listeners = new Set<() => void>();
let pins: string[] = (() => {
  try {
    return pinsOf(localStore()?.getItem(PINS_KEY));
  } catch {
    return [];
  }
})();

/** Pins `repo` to Home, or lets it go. Without storage it holds for this tab only. */
export function togglePin(repo: string) {
  pins = toggled(pins, repo);
  const st = localStore();
  if (st) writeSafe(st, PINS_KEY, JSON.stringify(pins));
  listeners.forEach((l) => l());
}

const onPins = (l: () => void) => {
  listeners.add(l);
  return () => void listeners.delete(l);
};
const pinsNow = () => pins;

/** The pins, re-rendering when they change. */
export function usePins(): string[] {
  return useSyncExternalStore(onPins, pinsNow);
}
