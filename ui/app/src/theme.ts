// Light, dark or the system's, kept in this browser (Settings › Appearance; atlas/prd/0002-ahto-ui-code-browser.md,
// the lake pages build, 2026-11-24). index.html applies the kept choice before the first paint; this module
// applies a change and follows the system while the choice is "system".
import { useSyncExternalStore } from "react";

export type Theme = "light" | "dark" | "system";
export const THEME_KEY = "ahto.theme";

const listeners = new Set<() => void>();
const dark = matchMedia("(prefers-color-scheme: dark)");

let theme: Theme = "system";
try {
  const t = localStorage.getItem(THEME_KEY);
  if (t === "light" || t === "dark") theme = t;
} catch {
  /* no storage: follows the system */
}

const apply = () => document.documentElement.classList.toggle("dark", theme === "dark" || (theme === "system" && dark.matches));
dark.addEventListener("change", apply);

export function setTheme(next: Theme) {
  theme = next;
  try {
    if (next === "system") localStorage.removeItem(THEME_KEY);
    else localStorage.setItem(THEME_KEY, next);
  } catch {
    /* no storage: holds for this tab only */
  }
  apply();
  listeners.forEach((l) => l());
}

export function useTheme(): Theme {
  return useSyncExternalStore(
    (l) => (listeners.add(l), () => void listeners.delete(l)),
    () => theme,
  );
}
