// The top bar's right end for a page that draws its own top bar, and a ticking clock. Added on
// 2026-11-23. The
// Reload button that lived here was removed on 2026-11-30: the lake reads itself again when it moves,
// and the Debugger's lists are read again every 15 seconds.
import { createContext, type ReactNode, useEffect, useState } from "react";
import type { RailItem } from "./views/workbench.tsx";

/** The app's top-right controls (the bell and the menu), for a page that draws its own
 *  top bar instead of the Frame's: the workbench at a repository (design artifact, project/*.dc.html). */
export const ShellEnd = createContext<ReactNode>(null);

/** The icon rail's destinations, which the top bar's menu lists when the rail is not drawn (below sm). The Shell
 *  (views/workbench.tsx) provides them from the lists it draws the rail from; `label` names the list. */
export const ShellNav = createContext<{ label: string; items: RailItem[] } | null>(null);

/** A clock for "3 minutes ago", ticking every 30 s, or every `everyMs`; 0 stops it. */
export function useNow(everyMs = 30_000) {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    if (!everyMs) return;
    setNow(Date.now());
    const t = setInterval(() => setNow(Date.now()), everyMs);
    return () => clearInterval(t);
  }, [everyMs]);
  return now;
}
