// How code reads in this browser (Settings › Appearance, PRD 0002 chunk 110, 2026-12-08): the colours (a code theme), the
// font size, the line height, wrapping and line numbers. Browser-only: one JSON value under CODE_KEY in localStorage,
// read through local.ts like the other browser preferences (theme.ts and devmode.ts keep their own keys; the Settings
// page puts all three together). No JSX and no DOM at import, so node --test can load it (test/code-prefs.test.ts).
//
// A code theme only repaints tokens: code-highlight.ts draws every token as var(--code-<tag>, <ahto colour>), and a
// theme is a block of those variables on <html data-code="..."> (light and dark apart), so one renderer serves the file
// view, the diff, the Debugger and the Settings preview, and a change of the page theme repaints at once.
import { useSyncExternalStore } from "react";
import { localStore, type Store } from "./local.ts";
import type { SyntaxTag } from "./code-highlight.ts";

export const CODE_KEY = "ahto.code";

export const CODE_THEMES = ["ahto", "github", "solarized", "contrast"] as const;
export type CodeTheme = (typeof CODE_THEMES)[number];
export const CODE_THEME_LABEL: Record<CodeTheme, string> = {
  ahto: "ahto (follows the theme)",
  github: "GitHub",
  solarized: "Solarized",
  contrast: "High contrast",
};

export type CodePrefs = { theme: CodeTheme; size: number; leading: number; wrap: boolean; numbers: boolean };
export const CODE_DEFAULT: CodePrefs = { theme: "ahto", size: 13, leading: 1.5, wrap: false, numbers: true };
export const SIZE_RANGE = { min: 10, max: 20, step: 1 } as const;
export const LEADING_RANGE = { min: 1.2, max: 2, step: 0.1 } as const;

const clamp = (n: number, lo: number, hi: number) => Math.min(hi, Math.max(lo, n));
const num = (v: unknown, r: { min: number; max: number; step: number }, d: number) => {
  if (typeof v !== "number" || !Number.isFinite(v)) return d;
  return Math.round(clamp(v, r.min, r.max) / r.step) * r.step;
};
/** Rounded to the step, so 1.2000000000000002 never reaches the page or the store. */
const tidy = (n: number) => Math.round(n * 100) / 100;

/** Every field made valid: a wrong or missing one takes its default, a number is held to its range. */
export function cleanPrefs(raw: unknown): CodePrefs {
  const o = (raw && typeof raw === "object" ? raw : {}) as Record<string, unknown>;
  return {
    theme: CODE_THEMES.includes(o.theme as CodeTheme) ? (o.theme as CodeTheme) : CODE_DEFAULT.theme,
    size: tidy(num(o.size, SIZE_RANGE, CODE_DEFAULT.size)),
    leading: tidy(num(o.leading, LEADING_RANGE, CODE_DEFAULT.leading)),
    wrap: typeof o.wrap === "boolean" ? o.wrap : CODE_DEFAULT.wrap,
    numbers: typeof o.numbers === "boolean" ? o.numbers : CODE_DEFAULT.numbers,
  };
}

/** The kept text read back; anything unreadable is the defaults. */
export function parsePrefs(text: string | null): CodePrefs {
  try {
    return cleanPrefs(text ? JSON.parse(text) : null);
  } catch {
    return cleanPrefs(null);
  }
}

/** The row height of a line, in px: the <pre>'s line height, which the file view's spacers must match. */
export const rowPx = (p: Pick<CodePrefs, "size" | "leading">) => Math.round(p.size * p.leading);
/** The style that sets a code box's size and line height. */
export const codeBoxStyle = (p: Pick<CodePrefs, "size" | "leading">) => ({ fontSize: `${p.size}px`, lineHeight: `${rowPx(p)}px` });

/** A store of the preferences over `st` (null: kept for this tab only). `set` keeps a valid result and tells the listeners. */
export function createCodePrefs(st: Store | null) {
  const listeners = new Set<() => void>();
  let now = CODE_DEFAULT;
  try {
    now = parsePrefs(st?.getItem(CODE_KEY) ?? null);
  } catch {
    /* unreadable: the defaults */
  }
  return {
    get: () => now,
    set(patch: Partial<CodePrefs>) {
      now = cleanPrefs({ ...now, ...patch });
      try {
        // The defaults are not kept: a browser that never chose has no key, and Reset has nothing to forget.
        if (JSON.stringify(now) === JSON.stringify(CODE_DEFAULT)) st?.removeItem(CODE_KEY);
        else st?.setItem(CODE_KEY, JSON.stringify(now));
      } catch {
        /* no room or no storage: holds for this tab only */
      }
      listeners.forEach((l) => l());
    },
    subscribe(l: () => void) {
      listeners.add(l);
      return () => void listeners.delete(l);
    },
  };
}

// ------------------------------------------------------------------ the colours

const TAGS: SyntaxTag[] = ["keyword", "string", "comment", "number", "constant", "function", "type", "property", "meta", "operator", "variable", "removed"];
type Palette = Record<SyntaxTag, string>;
const pal = (c: string): Palette => Object.fromEntries(TAGS.map((t, i) => [t, c.split(" ")[i]])) as Palette;

/** A palette is written in TAGS order: keyword string comment number constant function type property meta operator variable removed. "ahto" has none: it is the tokens' own tone colours, which follow the theme. */
export const PALETTES: Record<Exclude<CodeTheme, "ahto">, { light: Palette; dark: Palette }> = {
  github: {
    light: pal("#cf222e #0a3069 #6e7781 #0550ae #0550ae #8250df #953800 #0550ae #116329 #24292f #24292f #82071e"),
    dark: pal("#ff7b72 #a5d6ff #8b949e #79c0ff #79c0ff #d2a8ff #ffa657 #79c0ff #7ee787 #c9d1d9 #c9d1d9 #ff7b72"),
  },
  solarized: {
    light: pal("#859900 #2aa198 #839496 #d33682 #cb4b16 #268bd2 #b58900 #268bd2 #6c71c4 #657b83 #586e75 #dc322f"),
    dark: pal("#859900 #2aa198 #657b83 #d33682 #cb4b16 #268bd2 #b58900 #268bd2 #6c71c4 #93a1a1 #93a1a1 #dc322f"),
  },
  contrast: {
    light: pal("#7a0099 #005c00 #444444 #0000cc #0000cc #003399 #7a3300 #00468c #005050 #000000 #000000 #b00000"),
    dark: pal("#ff9eff #8fff8f #c8c8c8 #9fc5ff #9fc5ff #ffd866 #ffb86c #7fdbff #66ffe0 #ffffff #ffffff #ff8080"),
  },
};

/** The stylesheet text that gives each theme its variables. */
export function codeThemeCss(): string {
  const block = (sel: string, p: Palette) => `${sel}{${TAGS.map((t) => `--code-${t}:${p[t]}`).join(";")}}`;
  return (Object.keys(PALETTES) as (keyof typeof PALETTES)[])
    .flatMap((k) => [block(`html[data-code="${k}"]`, PALETTES[k].light), block(`html.dark[data-code="${k}"]`, PALETTES[k].dark)])
    .join("\n");
}

const store = createCodePrefs(localStore());

function paint(p: CodePrefs) {
  if (typeof document === "undefined") return;
  if (!document.getElementById("ahto-code-themes")) {
    const s = document.createElement("style");
    s.id = "ahto-code-themes";
    s.textContent = codeThemeCss();
    document.head.appendChild(s);
  }
  if (p.theme === "ahto") delete document.documentElement.dataset.code;
  else document.documentElement.dataset.code = p.theme;
}
paint(store.get());
store.subscribe(() => paint(store.get()));

export const codePrefs = () => store.get();
export const setCodePrefs = (patch: Partial<CodePrefs>) => store.set(patch);
export const resetCodePrefs = () => store.set(CODE_DEFAULT);
export function useCodePrefs(): CodePrefs {
  return useSyncExternalStore(store.subscribe, store.get);
}
