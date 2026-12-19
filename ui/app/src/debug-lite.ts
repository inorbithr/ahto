// The parts of the Debugger that pages in the entry need: its addresses, whether it is off, the row matcher and the
// probe-site message. debug.ts holds the reads and the rest (and the API catalog), and loads with the pages that use it
// (study 0073, follow-up 2026-12-14); it re-exports these, so tests and the Debugger import from one place.
import type { Info } from "./api.ts";
import { nameKey } from "./lake-data.ts";

/** The Debugger's tabs, and the address of one with its filters. */
export type DebugTab = "overview" | "traces" | "logs" | "crashes" | "probes" | "runs" | "agents" | "tap";
export const debuggerAt = (tab: DebugTab = "overview", q: Record<string, string> = {}) => {
  const p = new URLSearchParams(tab === "overview" ? q : { tab, ...q }).toString();
  return `#/debugger${p ? `?${p}` : ""}`;
};

/** Whether the Debugger is off on this gateway: on a public server, one open to other machines, or one that
 *  refuses its reads. Every page that offers a Debugger action asks this, so none offers what the gateway hides. */
export const debugOff = (info: Pick<Info, "public" | "allow_remote" | "denied_rpcs">) =>
  info.public || info.allow_remote || !!info.denied_rpcs?.includes("ahto.debug.v1.DebugService.ListTargets");

/** The rows whose text (`text` of the row and its place in the list) has `typed` in it, any case and without accents
 *  (the key the people merge compares names by, `nameKey`: "jose" finds "José"); all of them when
 *  nothing is typed. Run on the whole list, before it is drawn as a window, so every match can be reached. The one
 *  matcher of the probe list and the hit list. */
export function rowsMatching<T>(rows: T[], typed: string, text: (r: T, i: number) => string): T[] {
  const t = nameKey(typed);
  return t ? rows.filter((r, i) => nameKey(text(r, i)).includes(t)) : rows;
}

/** Why `line` cannot be probed in a build whose site lines are `sites` (null: not known, any line), or "". */
export const siteProblem = (sites: Set<number> | null | undefined, line: number): string =>
  !sites || sites.has(line) ? "" : sites.size ? `The running build has no probe site on line ${line}. Pick a marked line.` : "The running build has no probe site in this file.";

