// One pager for every list in the UI (ADR 0004: every list RPC takes page_size and page_token and answers
// next_page_token). A view reads its first page with its own loader; `useMore` keeps the pages after it,
// and `MoreFooter` (parts.tsx) is the button under the table. Used by repositories, history, findings,
// dependencies and advisories.
import { useMemo, useState } from "react";
import { readError } from "./api.ts";

/** One page of a list: its rows and the token for the next page ("" when this is the last). */
export type Page<T> = { rows: T[]; next: string };

/** `rows` with `page` after them. With `id`, a row already shown is not shown twice: a page boundary
 *  can move under a newer snapshot or a sync, and the same row then comes on two pages. */
export function addPage<T>(rows: readonly T[], page: Page<T>, id?: (row: T) => string): Page<T> {
  if (!id) return { rows: [...rows, ...page.rows], next: page.next };
  const seen = new Set(rows.map(id));
  const added = page.rows.filter((r) => {
    const k = id(r);
    if (seen.has(k)) return false;
    seen.add(k);
    return true;
  });
  return { rows: [...rows, ...added], next: page.next };
}

type More<T> = { key: string; rows: T[]; next: string; busy: boolean; error: string | null };

/** A list's further pages after the first answer (`first`, `firstNext`) for the question `key`: `rows` is
 *  every row so far, `more()` reads the next page. A new question starts again from its own first page;
 *  the same question asked again (a reload) keeps the pages read so far, deduplicated by `id`. */
export function useMore<T>(
  key: string,
  first: readonly T[] | undefined,
  firstNext: string,
  page: (token: string) => Promise<Page<T>>,
  id?: (row: T) => string,
) {
  const [m, setM] = useState<More<T> | null>(null);
  const extra = m?.key === key ? m : null;
  // `id` is a fresh function at each call site's render and reads the same field, so it is not a dependency.
  const rows = useMemo(() => addPage(first ?? [], { rows: extra?.rows ?? [], next: "" }, id).rows, [first, extra]);
  const next = extra ? extra.next : firstNext;
  const more = () => {
    if (!next || extra?.busy) return;
    const base: More<T> = extra ?? { key, rows: [], next, busy: false, error: null };
    setM({ ...base, busy: true });
    page(next).then(
      (r) => setM((x) => (x && x.key !== key ? x : { key, rows: [...base.rows, ...r.rows], next: r.next, busy: false, error: null })),
      (e: unknown) => setM((x) => (x && x.key !== key ? x : { ...base, busy: false, error: readError(e) })),
    );
  };
  return { rows, next, busy: !!extra?.busy, error: extra?.error ?? null, more };
}

export type MoreState = Pick<ReturnType<typeof useMore<unknown>>, "next" | "busy" | "error" | "more">;
