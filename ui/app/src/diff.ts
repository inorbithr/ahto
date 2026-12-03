// Line diffs for the file page's "before and after" (atlas/prd/0002-ahto-ui-code-browser.md, chunk 21). Pure,
// so test/diff.test.ts checks it on its own. Written for ahto on 2026-11-24.
//
// diffLines is Myers' O(ND) greedy diff (E. W. Myers, "An O(ND) Difference Algorithm and Its Variations",
// Algorithmica 1986) over interned lines, after cutting the common head and tail. Each step d keeps only
// its 2d+1 diagonals, so the trace is O(D²) numbers; past MAX_EDITS the middle is given as one removal and one
// addition (still a correct diff, not the shortest) and the result says so with `rough`.

/** One line of a diff. `a` is its number in the old text, `b` in the new, both 1-based; a removed line has
 *  no `b`, an added one no `a`. */
export type Row = { kind: "same" | "del" | "add"; a: number | null; b: number | null };

export type Diff = { rows: Row[]; added: number; removed: number; rough: boolean };

/** Past this many changed lines the middle is not aligned line by line. */
export const MAX_EDITS = 2000;

/** Work counter a test can pass to diffLines: `steps` is every line comparison and every diagonal visited, so a
 *  test checks the cost of a diff by counting, not by the clock. */
export type Work = { steps: number };

export function diffLines(a: string[], b: string[], maxEdits = MAX_EDITS, work?: Work): Diff {
  // Intern the lines: equal lines get equal numbers, so the inner loop compares integers.
  const ids = new Map<string, number>();
  const intern = (l: string[]) => Int32Array.from(l, (s) => ids.get(s) ?? (ids.set(s, ids.size), ids.size - 1));
  const A = intern(a);
  const B = intern(b);
  let head = 0;
  while (head < A.length && head < B.length && A[head] === B[head]) head++;
  let tail = 0;
  while (tail < A.length - head && tail < B.length - head && A[A.length - 1 - tail] === B[B.length - 1 - tail]) tail++;
  if (work) work.steps += head + tail + A.length + B.length; // interning and trimming: linear by construction
  const n = A.length - head - tail;
  const m = B.length - head - tail;

  const rows: Row[] = [];
  for (let i = 0; i < head; i++) rows.push({ kind: "same", a: i + 1, b: i + 1 });
  const mid = middle(A, B, head, n, m, maxEdits, work);
  for (const [k, i, j] of mid.ops) rows.push(k === 0 ? { kind: "same", a: head + i + 1, b: head + j + 1 } : k < 0 ? { kind: "del", a: head + i + 1, b: null } : { kind: "add", a: null, b: head + j + 1 });
  for (let t = 0; t < tail; t++) rows.push({ kind: "same", a: A.length - tail + t + 1, b: B.length - tail + t + 1 });
  let added = 0;
  let removed = 0;
  for (const r of rows) {
    if (r.kind === "add") added++;
    else if (r.kind === "del") removed++;
  }
  return { rows, added, removed, rough: mid.rough };
}

/** The edit script of A[off, off+n) against B[off, off+m): [0 same | -1 del | 1 add, i, j] with i and j counted
 *  from `off`, removals before additions in each change. */
function middle(A: Int32Array, B: Int32Array, off: number, n: number, m: number, maxEdits: number, work?: Work): { ops: [number, number, number][]; rough: boolean } {
  const ops: [number, number, number][] = [];
  const blunt = () => {
    for (let i = 0; i < n; i++) ops.push([-1, i, 0]);
    for (let j = 0; j < m; j++) ops.push([1, 0, j]);
  };
  if (!n || !m) {
    blunt();
    return { ops, rough: false };
  }
  const max = Math.min(n + m, maxEdits);
  // v[k] is the furthest x on diagonal k = x - y, stored at k + max + 1; trace[d] is v's 2d+3 cells around 0
  // after step d.
  const size = 2 * max + 3;
  const v = new Int32Array(size);
  const z = max + 1;
  const trace: Int32Array[] = [];
  let found = -1;
  for (let d = 0; d <= max && found < 0; d++) {
    for (let k = -d; k <= d; k += 2) {
      let x = k === -d || (k !== d && v[z + k - 1] < v[z + k + 1]) ? v[z + k + 1] : v[z + k - 1] + 1;
      let y = x - k;
      if (work) work.steps++;
      while (x < n && y < m && A[off + x] === B[off + y]) {
        x++;
        y++;
        if (work) work.steps++;
      }
      v[z + k] = x;
      if (x >= n && y >= m) {
        found = d;
        break;
      }
    }
    trace.push(v.slice(z - d - 1, z + d + 2));
  }
  if (found < 0) {
    blunt();
    return { ops, rough: true };
  }
  // Walk back from (n, m) through the trace.
  const back: [number, number, number][] = [];
  let x = n;
  let y = m;
  for (let d = found; d > 0; d--) {
    const prev = trace[d - 1];
    const at = (k: number) => prev[k + d]; // prev covers k in [-d, d]
    const k = x - y;
    const down = k === -d || (k !== d && at(k - 1) < at(k + 1));
    const pk = down ? k + 1 : k - 1;
    const px = at(pk);
    const py = px - pk;
    while (x > px + (down ? 0 : 1) && y > py + (down ? 1 : 0)) {
      x--;
      y--;
      back.push([0, x, y]);
    }
    back.push(down ? [1, px, py] : [-1, px, py]);
    x = px;
    y = py;
  }
  while (x > 0 && y > 0) {
    x--;
    y--;
    back.push([0, x, y]);
  }
  back.reverse();
  // Within each run of changes, removals first: the way a reader expects a replaced block.
  for (let i = 0; i < back.length; ) {
    if (back[i][0] === 0) {
      ops.push(back[i++]);
      continue;
    }
    const run: [number, number, number][] = [];
    while (i < back.length && back[i][0] !== 0) run.push(back[i++]);
    for (const r of run) if (r[0] < 0) ops.push(r);
    for (const r of run) if (r[0] > 0) ops.push(r);
  }
  return { ops, rough: false };
}

/** A run of rows to show, or unchanged rows folded away (`gap`) that a click opens. */
export type Part = { kind: "rows"; rows: Row[] } | { kind: "gap"; rows: Row[] };

/** The rows with unchanged runs longer than 2·context + 1 folded, keeping `context` lines around each change.
 *  A diff with no change is one gap. */
export function foldRows(rows: Row[], context = 3): Part[] {
  const out: Part[] = [];
  const push = (kind: Part["kind"], r: Row[]) => {
    if (!r.length) return;
    const last = out.at(-1);
    if (last && last.kind === kind) last.rows.push(...r);
    else out.push({ kind, rows: [...r] });
  };
  let i = 0;
  while (i < rows.length) {
    if (rows[i].kind !== "same") {
      const s = i;
      while (i < rows.length && rows[i].kind !== "same") i++;
      push("rows", rows.slice(s, i));
      continue;
    }
    const s = i;
    while (i < rows.length && rows[i].kind === "same") i++;
    const run = rows.slice(s, i);
    const lead = s === 0 ? 0 : context; // after a change
    const trail = i === rows.length ? 0 : context; // before a change
    if (run.length <= lead + trail + 1) push("rows", run);
    else {
      push("rows", run.slice(0, lead));
      push("gap", run.slice(lead, run.length - trail));
      push("rows", run.slice(run.length - trail));
    }
  }
  return out;
}

/** Rows side by side: each removal beside the addition at the same place in its change, unchanged lines on
 *  both sides. */
export function pairRows(rows: Row[]): { left: Row | null; right: Row | null }[] {
  const out: { left: Row | null; right: Row | null }[] = [];
  for (let i = 0; i < rows.length; ) {
    if (rows[i].kind === "same") {
      out.push({ left: rows[i], right: rows[i] });
      i++;
      continue;
    }
    const del: Row[] = [];
    const add: Row[] = [];
    while (i < rows.length && rows[i].kind === "del") del.push(rows[i++]);
    while (i < rows.length && rows[i].kind === "add") add.push(rows[i++]);
    for (let k = 0; k < Math.max(del.length, add.length); k++) out.push({ left: del[k] ?? null, right: add[k] ?? null });
  }
  return out;
}

/** Each row's change number (0 for unchanged), counting runs of removed and added lines from 1; and how many. */
export function changesOf(rows: Row[]): { at: number[]; count: number } {
  const at: number[] = [];
  let count = 0;
  for (let i = 0; i < rows.length; i++) {
    if (rows[i].kind === "same") at.push(0);
    else {
      if (i === 0 || rows[i - 1].kind === "same") count++;
      at.push(count);
    }
  }
  return { at, count };
}

/** The run of changed rows, with `context` unchanged rows around it, nearest to line `line` of the new text:
 *  what a crash page shows of a file's changes beside the line that broke. Null when nothing changed. */
export function hunkNear(rows: Row[], line: number, context = 2): Row[] | null {
  let best: Row[] | null = null;
  let gap = Infinity;
  for (const p of foldRows(rows, context)) {
    if (p.kind !== "rows" || !p.rows.some((r) => r.kind !== "same")) continue;
    const bs = p.rows.flatMap((r) => (r.b == null ? [] : [r.b]));
    const lo = Math.min(...bs);
    const hi = Math.max(...bs);
    const d = !bs.length ? Infinity : line < lo ? lo - line : line > hi ? line - hi : 0;
    if (!best || d < gap) [best, gap] = [p.rows, d];
  }
  return best;
}
