// The City board's geometry, kept apart from the view so it can be tested and so a building can be drawn by a
// memoized component that depends on the turn, the board size and the projection alone (not on the pan or zoom).
// Written for ahto on 2026-12-12 (atlas/studies/0073, "Follow-up 2026-12-12: the city memo (PR 10)").

/** The isometric axes: the x axis runs down-right, the y axis down-left. */
export const ISO = { c: Math.cos(Math.PI / 6), s: Math.sin(Math.PI / 6) };

/** The board turned a quarter at a time around its middle (`size` is the board's side). */
export function turnXY(size: number, turn: number, x: number, y: number): [number, number] {
  for (let i = 0; i < turn % 4; i++) [x, y] = [size - y, x];
  return [x, y];
}

/** A board point (and a height `z`) on the screen: straight down when `flat`, else isometric. */
export function project(
  size: number,
  turn: number,
  flat: boolean,
  x: number,
  y: number,
  z = 0,
): readonly [number, number] {
  const [a, b] = turnXY(size, turn, x, y);
  return flat ? [a, b] : [(a - b) * ISO.c, (a + b) * ISO.s - z];
}

/** Buildings back to front for the painter: the farthest from the viewer first. Does not touch its input. */
export function depthOrder<T extends { x: number; y: number }>(buildings: T[], size: number, turn: number): T[] {
  const depth = (b: T) => {
    const [a, d] = turnXY(size, turn, b.x, b.y);
    return a + d;
  };
  return [...buildings].sort((a, b) => depth(a) - depth(b));
}
