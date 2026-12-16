// The Overview's tab panels (study 0073, PR 12): a panel is built when its tab is shown and kept while the data it is
// built from stays the same, so a tab click builds only the tab shown and never the hidden ones. Written for ahto on
// 2026-12-13.

/** A cache of one built panel per tab. `panel(tab, build, deps)` returns the panel kept for `tab` when every dep is
 *  the same value as when it was built (Object.is), else calls `build` and keeps what it returns. */
export function panelCache() {
  const kept = new Map<string, { deps: readonly unknown[]; built: unknown }>();
  return function panel<T>(
    tab: string,
    build: () => T,
    deps: readonly unknown[],
  ): T {
    const k = kept.get(tab);
    if (
      k &&
      k.deps.length === deps.length &&
      k.deps.every((d, i) => Object.is(d, deps[i]))
    )
      return k.built as T;
    const built = build();
    kept.set(tab, { deps, built });
    return built;
  };
}
