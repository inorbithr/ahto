// The top bar's right end for a page that draws its own top bar, and a ticking clock. Copied from eye
// (ui/app/src/pages.tsx, 2026-11-23); the rest of that file is eye's own pages and was left out. The
// Reload button that lived here was removed on 2026-11-30: the lake reads itself again when it moves,
// and the Debugger's lists are read again every 15 seconds.
import { createContext, type ReactNode, useEffect, useState } from "react";

/** The app's top-right controls (the bell and the menu), for a page that draws its own
 *  top bar instead of the Frame's: the workbench at a repository (design artifact, project/*.dc.html). */
export const ShellEnd = createContext<ReactNode>(null);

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
