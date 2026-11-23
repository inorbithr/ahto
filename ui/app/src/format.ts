// Text helpers. `initials` is copied from eye (ui/app/src/format.ts, 2026-11-23); `agoText` is ahto's own.

/** "Nevio Vesic" is "NV"; nothing is "?". */
export const initials = (name: string) =>
  name
    .split(/\s+/)
    .filter(Boolean)
    .slice(0, 2)
    .map((w) => w[0]?.toUpperCase())
    .join("") || "?";

/** "just now", "12 s ago", "3 min ago", "2 h ago" from epoch milliseconds. */
export function agoText(at: number, now = Date.now()): string {
  const s = Math.max(0, Math.round((now - at) / 1000));
  if (s < 5) return "just now";
  if (s < 60) return `${s} s ago`;
  if (s < 3600) return `${Math.floor(s / 60)} min ago`;
  return `${Math.floor(s / 3600)} h ago`;
}
