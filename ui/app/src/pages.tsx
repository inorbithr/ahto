// The frame's actions slot and a ticking clock. Copied from eye (ui/app/src/pages.tsx, 2026-11-23);
// the rest of that file is eye's own pages and was left out. `useReload` is ahto's: the one Reload
// button for every page (Home, Services and the code pages had their own until 2026-11-23).
import { cn } from "@inorbithr/ui/frame/cn";
import { RefreshCw } from "lucide-react";
import { createContext, type ReactNode, useContext, useEffect, useRef, useState } from "react";
import { headerButton } from "./parts.tsx";

/** Pages put their header buttons in the frame through this. */
export const ActionsSlot = createContext<(n: ReactNode) => void>(() => {});
export function useActions(node: ReactNode, deps: unknown[]) {
  const set = useContext(ActionsSlot);
  useEffect(() => set(node), deps);
  useEffect(() => () => set(null), [set]);
}

/** The app's top-right controls (actions, Live, the gateway, the bell, Help), for a page that draws its own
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

/** Reload in the frame's actions: `reload` runs on a click. It is kept in a ref, so a new function each
 *  render (useLoad's reload is one) does not put the button in again. */
export function useReload(reload: () => void, title = "Read again") {
  const again = useRef(reload);
  again.current = reload;
  useActions(
    <button type="button" className={cn(headerButton, "size-8 justify-center px-0 [&>svg]:size-4")} onClick={() => again.current()} title={title}>
      <RefreshCw />
      {/* The icon alone, beside the top bar's menu; a screen reader still hears the word. */}
      <span className="sr-only">Reload</span>
    </button>,
    [title],
  );
}
