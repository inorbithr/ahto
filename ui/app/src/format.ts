// Text helpers. `initials` and `bytesText` are copied from eye (ui/app/src/format.ts, 2026-11-23); `agoText` and `whenText` are ahto's own.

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

/** "512 B", "3.4 KB", "48 KB", "1.2 MB". */
export function bytesText(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1 << 20) return `${(n / 1024).toFixed(n < 10_240 ? 1 : 0)} KB`;
  return `${(n / (1 << 20)).toFixed(1).replace(/\.0$/, "")} MB`;
}

/** `agoText` within two days, the day (2026-11-23, UTC) before that. */
export const whenText = (at: number, now = Date.now()) => (now - at < 48 * 3600_000 ? agoText(at, now) : new Date(at).toISOString().slice(0, 10));

/** A text's lines; a final newline does not make an empty last line. "" is no lines. */
export function textLines(text: string): string[] {
  if (!text) return [];
  const lines = text.split(/\r?\n/);
  if (lines.at(-1) === "") lines.pop();
  return lines;
}
