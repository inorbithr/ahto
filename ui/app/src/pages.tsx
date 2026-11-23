// The frame's actions slot and a ticking clock. Copied from eye (ui/app/src/pages.tsx, 2026-11-23);
// the rest of that file is eye's own pages and was left out.
import { createContext, type ReactNode, useContext, useEffect, useState } from "react";

/** Pages put their header buttons in the frame through this. */
export const ActionsSlot = createContext<(n: ReactNode) => void>(() => {});
export function useActions(node: ReactNode, deps: unknown[]) {
  const set = useContext(ActionsSlot);
  useEffect(() => set(node), deps);
  useEffect(() => () => set(null), [set]);
}

/** A clock for "3 minutes ago", ticking every 30 s. */
export function useNow() {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), 30_000);
    return () => clearInterval(t);
  }, []);
  return now;
}
