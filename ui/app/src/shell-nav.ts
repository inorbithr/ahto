// The destinations the icon rail shows, as the top bar's menu lists them below the rail's width (sm, 640 px).
// The Shell (views/workbench.tsx) builds the list once from the same `rail` and `foot` it draws the rail from,
// so the rail and the menu cannot differ (atlas/prd/0002, chunk 126; issue #1478, item A).

/** What the menu needs of a rail link. The Shell's RailItem has these and more. */
export type NavDestination = { href: string; label: string; badge?: number; active?: boolean; dim?: boolean };

/** The menu's list: the rail's links in order, then its foot (Settings), each destination once. */
export function menuDestinations<T extends NavDestination>(rail: readonly T[], foot: readonly T[]): T[] {
  const seen = new Set<string>();
  return [...rail, ...foot].filter((d) => !seen.has(d.href) && !!seen.add(d.href));
}

/** A destination's accessible name: its label, and how many things wait on the person there. */
export const destinationName = (d: NavDestination) => (d.badge ? `${d.label}, ${d.badge} waiting` : d.label);
