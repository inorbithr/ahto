// Where a hover panel opens (study 0025, step 2): the pure part of parts.tsx's useHoverPanel, kept here so the
// tests can run it without React. Written for ahto on 2026-11-28.

export type PanelAt = { left: number; top?: number; bottom?: number; width: number; maxHeight: number };

/**
 * Where a panel `width` wide and up to `room` tall opens next to the box `r`, in a window `w` by `h`: below
 * it, or above when there is less than `room` below and more above. It is no taller than the side it opens
 * on, so a long panel scrolls inside instead of running off the screen.
 */
export function panelAt(r: { left: number; top: number; bottom: number }, width: number, room: number, w: number, h: number): PanelAt {
  const wide = Math.min(width, w - 32);
  const left = Math.min(Math.max(16, r.left), w - wide - 16);
  const below = h - r.bottom - 6 - 16;
  const above = r.top - 6 - 16;
  return below < room && above > below
    ? { left, width: wide, bottom: h - r.top + 6, maxHeight: above }
    : { left, width: wide, top: r.bottom + 6, maxHeight: below };
}
