// The one scroll cue for a row or a table that scrolls sideways (#1478, items 2, 7 and 9): which edges have more
// content past them. Pure, so the rule is tested without a browser; `ScrollStrip` (parts.tsx) applies it.

/** Which physical edges of a sideways scroller have more content past them. */
export type CueSides = { left: boolean; right: boolean };

/** `scrollLeft`, `scrollWidth` and `clientWidth` of the scroller, and whether it reads right to left. A browser
 *  counts `scrollLeft` from the start edge: 0 there, then positive going on (negative in a right-to-left box). Less
 *  than 2 px past an edge is rounding, not content. */
export function cueSides(scrollLeft: number, scrollWidth: number, clientWidth: number, rtl = false): CueSides {
  const away = Math.abs(scrollLeft);
  const more = scrollWidth - clientWidth;
  if (!(more > 1)) return { left: false, right: false };
  const before = away > 1;
  const after = more - away > 1;
  return rtl ? { left: after, right: before } : { left: before, right: after };
}

/** The value of the scroller's `data-cue` attribute: "" when nothing hides, else `left`, `right` or `both`. */
export function cueName(s: CueSides): "" | "left" | "right" | "both" {
  return s.left && s.right ? "both" : s.left ? "left" : s.right ? "right" : "";
}
