// The task tree's client for the Tasks page: the REST calls of ahto.task.v1 (proto/ahto/task/v1), the live
// watch, and the pure helpers the board draws with (columns, rollups, the guards a move meets, history lines).
// JSON is the gateway's protobuf JSON: snake case in bodies and in a google.rpc.Status `details`.

import { ApiError, call, stream } from "./api.ts";
import { localStore, type Store } from "./local.ts";
import type { Connect } from "./watch.ts";

export type StateKey = "backlog" | "ready" | "doing" | "review" | "done" | "dropped";
export type Task = {
  id: string;
  parent_id: string;
  rank: string;
  title: string;
  body: string;
  state: string;
  size: string;
  hours: number;
  start_on: string;
  due_on: string;
  labels: string[];
  assignee: string;
  repository_id: string;
  acceptance: string[];
  evidence: string[];
  pr: string;
  deleted: boolean;
  version: string;
  created_at: string;
  created_by: string;
  updated_at: string;
};
export type Op = { op_id: string; peer_id: string; seq: string; hlc: string; task_id: string; kind: string; body: string; at: string };
export type Link = { from_id: string; to_id: string; kind: string; title: string; state: string };
export type Rollup = { total: number; done: number; dropped: number; hours: number; latest_due_on: string };
export type TaskView = { task: Task; path: Task[]; children: Task[]; open_children: number; rollup?: Rollup; links: Link[] };

/** The six columns, in order, with the dot each one wears. */
export const STATES: { k: StateKey; name: string; tone: "idle" | "info" | "running" | "warn" | "ok" | "bad" }[] = [
  { k: "backlog", name: "Backlog", tone: "idle" },
  { k: "ready", name: "Ready", tone: "info" },
  { k: "doing", name: "Doing", tone: "running" },
  { k: "review", name: "Review", tone: "warn" },
  { k: "done", name: "Done", tone: "ok" },
  { k: "dropped", name: "Dropped", tone: "bad" },
];
export const stateKey = (s: string): StateKey => (s.replace(/^STATE_/, "").toLowerCase() || "backlog") as StateKey;
export const stateEnum = (k: StateKey) => `STATE_${k.toUpperCase()}`;
export const stateName = (s: string) => STATES.find((x) => x.k === stateKey(s))?.name ?? s;
export const closed = (s: string) => ["done", "dropped"].includes(stateKey(s));

const q = (o: Record<string, string | number | boolean | undefined>) =>
  Object.entries(o)
    .filter(([, v]) => v !== undefined && v !== "" && v !== false)
    .map(([k, v]) => `${k}=${encodeURIComponent(String(v))}`)
    .join("&");

/** Every task under `parent` (every task when empty), all levels, in tree order; at most `pages` pages of 1000. */
export async function listTree(parent: string, pages = 5): Promise<Task[]> {
  const out: Task[] = [];
  let token = "";
  for (let i = 0; i < pages; i++) {
    const r = await call<{ tasks?: Task[]; next_page_token?: string }>(`/v1/tasks?${q({ parent_id: parent, depth: 0, page_size: 1000, page_token: token })}`);
    out.push(...(r.tasks ?? []));
    token = r.next_page_token ?? "";
    if (!token) break;
  }
  return out;
}
export const getTask = (id: string) => call<TaskView>(`/v1/tasks/${encodeURIComponent(id)}`);
export const listNext = (parent: string) =>
  call<{ tasks?: Task[] }>(`/v1/tasks/next?${q({ parent_id: parent, page_size: 100 })}`).then((r) => r.tasks ?? []);
export const listHistory = (id: string, size = 30) =>
  call<{ ops?: Op[] }>(`/v1/tasks/history?${q({ task_id: id, page_size: size })}`).then((r) => r.ops ?? []);

export type Move = { expected_version: string; state: StateKey; reason?: string; evidence?: string[]; pr?: string; force_reason?: string };
export const setState = (id: string, m: Move) =>
  call<{ task: Task }>(`/v1/tasks/${encodeURIComponent(id)}/state`, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ ...m, state: stateEnum(m.state) }),
  });

export type PlanItem = { task_id: string; title: string; hours: number; ends: boolean; due_on: string };
export type PlanDay = { day: string; hours: number; items: PlanItem[] };
export type Miss = { task: Pick<Task, "id" | "title">; reason: string; ends_on: string; task_ids: string[]; due_on: string };
export type Plan = { days: PlanDay[]; misses: Miss[]; planned: number; unestimated: number; ends_on: string; truncated?: boolean };

/** The plan of the open tasks under `root` (every open task when empty), every page of days (PlanTasks, GET /v1/tasks/plan). */
export async function planTasks(root: string, pages = 10): Promise<Plan> {
  const out: Plan = { days: [], misses: [], planned: 0, unestimated: 0, ends_on: "" };
  let token = "";
  for (let i = 0; i < pages; i++) {
    const r = await call<Partial<Plan> & { next_page_token?: string }>(`/v1/tasks/plan?${q({ root_id: root, page_size: 1000, page_token: token })}`);
    out.days.push(...(r.days ?? []));
    out.misses.push(...(r.misses ?? [])); // the misses come on the first page only
    out.planned = r.planned ?? 0;
    out.unestimated = r.unestimated ?? 0;
    out.ends_on = r.ends_on ?? "";
    token = r.next_page_token ?? "";
    if (!token || !(r.days ?? []).length) {
      token = ""; // the end, or a page with no days, which would never end
      break;
    }
  }
  if (token) out.truncated = true; // the page cap was reached with more to read
  return out;
}

const MISS_WORDS: Record<string, string> = {
  overdue: "Already overdue",
  after_due: "Ends after its due day",
  dependency_cycle: "Waits in a loop of dependencies",
  beyond_horizon: "Would end more than 3660 days out",
};
export const missText = (m: Pick<Miss, "reason" | "ends_on">) => {
  const w = MISS_WORDS[m.reason] ?? m.reason;
  return m.ends_on ? `${w}, planned to end ${m.ends_on}` : w;
};

/** Where a card goes when it is dropped on, or nudged past, a sibling in its column: the MoveTask fields, or null
 *  when the two are not siblings (a rank orders only the children of one parent) or nothing changes. */
export function reorderArgs(cards: Pick<Task, "id" | "parent_id">[], id: string, overId: string) {
  const from = cards.findIndex((c) => c.id === id);
  const to = cards.findIndex((c) => c.id === overId);
  if (from < 0 || to < 0 || from === to || cards[from].parent_id !== cards[to].parent_id) return null;
  return { parent_id: cards[from].parent_id, ...(from < to ? { after_id: overId } : { before_id: overId }) };
}

/** The nearest card above (-1) or below (1) `id` in the column that has the same parent, or "". */
export function siblingBeside(cards: Pick<Task, "id" | "parent_id">[], id: string, dir: -1 | 1): string {
  const i = cards.findIndex((c) => c.id === id);
  if (i < 0) return "";
  for (let j = i + dir; j >= 0 && j < cards.length; j += dir) if (cards[j].parent_id === cards[i].parent_id) return cards[j].id;
  return "";
}

/** `cards` with `id` put where `args` say, as the server will order them. */
export function reordered<T extends Pick<Task, "id">>(cards: T[], id: string, args: { before_id?: string; after_id?: string }): T[] {
  const t = cards.find((c) => c.id === id);
  const at = args.before_id ?? args.after_id;
  if (!t || !at) return cards;
  const rest = cards.filter((c) => c.id !== id);
  const i = rest.findIndex((c) => c.id === at);
  if (i < 0) return cards;
  rest.splice(args.before_id ? i : i + 1, 0, t);
  return rest;
}

export type Place = { expected_version: string; parent_id: string; before_id?: string; after_id?: string };
/** MoveTask: place a task among its siblings (the rank is the server's). */
export const moveTask = (id: string, p: Place) =>
  call<{ task: Task }>(`/v1/tasks/${encodeURIComponent(id)}/move`, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify(p),
  });

/** The task log as it is written, one op per message (WatchTasks); the stream ends only on a failure. */
export const connectTasks: Connect<Op> = (on, fail) => {
  const ctl = new AbortController();
  stream(
    { rpc: "task_watch_tasks", path: "/v1/tasks/watch", body: {} },
    (m) => {
      const op = (m as { op?: Op }).op;
      if (op) on(op);
    },
    ctl.signal,
  ).then(
    () => !ctl.signal.aborted && fail(new Error("the stream ended")),
    (e) => !ctl.signal.aborted && fail(e),
  );
  return () => ctl.abort();
};

// ---- Refusals: a guard the server would not pass (ahto.task.v1.Refusal, Conflict).

export type Guard = "dependencies_done" | "open_children" | "evidence" | "reason";
export type Refusal = { guard: Guard; message: string; forceable: boolean; taskIds: string[] };

const detail = (e: unknown, type: string) =>
  e instanceof ApiError ? (e.details.find((d) => typeof (d as { "@type"?: unknown })["@type"] === "string" && (d as { "@type": string })["@type"].endsWith(type)) as Record<string, unknown> | undefined) : undefined;

/** The refusal in a failed SetState, if the failure is one. */
export function refusalOf(e: unknown): Refusal | null {
  const d = detail(e, "ahto.task.v1.Refusal");
  if (!d) return null;
  const ids = (d.taskIds ?? d.task_ids) as unknown;
  return { guard: String(d.guard ?? "") as Guard, message: String(d.message ?? ""), forceable: d.forceable !== false, taskIds: Array.isArray(ids) ? ids.map(String) : [] };
}
/** The version the task is at, when a SetState lost a race (code aborted). */
export function conflictOf(e: unknown): string | null {
  const c = detail(e, "ahto.task.v1.Conflict")?.current as Record<string, unknown> | undefined;
  return c && typeof c.version === "string" ? c.version : null;
}

/** The guards a move needs fields for, known before asking the server: evidence for done, a reason for dropped
 *  and for leaving done. Dependencies and open subtasks are the server's to say. */
export function fieldGuards(t: Pick<Task, "state" | "evidence" | "pr">, to: StateKey): Guard[] {
  const g: Guard[] = [];
  if (to === "done" && !t.evidence.length && !t.pr) g.push("evidence");
  if (to === "dropped" || (stateKey(t.state) === "done" && to !== "done")) g.push("reason");
  return g;
}
export function guardText(g: Guard, from: string, ids: number): string {
  switch (g) {
    case "dependencies_done":
      return "It depends on tasks that are not done or dropped.";
    case "open_children":
      return `${ids} of its subtasks ${ids === 1 ? "is" : "are"} still open.`;
    case "evidence":
      return "Done needs evidence or a pull request.";
    case "reason":
      return stateKey(from) === "done" ? "Leaving done needs a reason." : "Dropping a task needs a reason.";
  }
}

// ---- What the board draws.

export type Roll = { total: number; closed: number; done: number; dropped: number; hours: number; due: string };

/** Each task's subtree rollup, from a flat list in tree order. */
export function rollups(tasks: Task[]): Map<string, Roll> {
  const kids = new Map<string, Task[]>();
  for (const t of tasks) kids.set(t.parent_id, [...(kids.get(t.parent_id) ?? []), t]);
  const out = new Map<string, Roll>();
  const walk = (id: string): Roll => {
    const r: Roll = { total: 0, closed: 0, done: 0, dropped: 0, hours: 0, due: "" };
    for (const c of kids.get(id) ?? []) {
      const k = stateKey(c.state);
      r.total++;
      if (k === "done") r.done++;
      if (k === "dropped") r.dropped++;
      if (k !== "dropped") r.hours += c.hours;
      if (c.due_on > r.due) r.due = c.due_on;
      const s = walk(c.id);
      r.total += s.total;
      r.done += s.done;
      r.dropped += s.dropped;
      r.hours += s.hours;
      if (s.due > r.due) r.due = s.due;
    }
    r.closed = r.done + r.dropped;
    out.set(id, r);
    return r;
  };
  for (const t of tasks) if (!out.has(t.id)) walk(t.id);
  return out;
}

/** Which tasks the board lists: the level below the scope, or every level. */
export type Scope = "children" | "tree";
export const parseScope = (s: string | null | undefined): Scope | null => (s === "children" || s === "tree" ? s : null);

/** How many cards a level may hold and still look like "one task": the board then opens one level deeper. */
const FEW_CARDS = 3;

/** The scope a board opens on when nobody chose one: the whole subtree when the level below the scope has few
 *  cards and some of them have tasks inside (so a tree with one root does not look like one task), else the level. */
export function defaultScope(tasks: Task[], scope: string): Scope {
  const level = tasks.filter((t) => t.parent_id === scope);
  if (!level.length || level.length > FEW_CARDS) return "children";
  const ids = new Set(level.map((t) => t.id));
  return tasks.some((t) => ids.has(t.parent_id)) ? "tree" : "children";
}

/** What an empty column says: when the tasks of its state sit below the level shown, how many and inside which
 *  card of the level ("12 done inside Supervisor"; "3 done below" when they sit in several). */
export function emptyText(tasks: Task[], scope: string, state: StateKey): { text: string; deeper: boolean } {
  const byId = new Map(tasks.map((t) => [t.id, t]));
  const deeper = tasks.filter((t) => t.parent_id !== scope && stateKey(t.state) === state);
  if (!deeper.length) return { text: "Nothing here", deeper: false };
  const tops = new Set<string>();
  for (const t of deeper) {
    let at = t;
    for (let hops = 0; at.parent_id !== scope && byId.has(at.parent_id) && hops < 1000; hops++) at = byId.get(at.parent_id)!;
    tops.add(at.title);
  }
  const where = tops.size === 1 ? `inside ${[...tops][0]}` : "below";
  return { text: `${deeper.length} ${stateName(state).toLowerCase()} ${where}`, deeper: true };
}

const SCOPE_KEY = "ahto.tasks.scope";
/** The remembered choice between Children and Whole subtree, per browser; null when none was made. */
export const storedScope = (st: Store | null = localStore()): Scope | null => {
  try {
    return parseScope(st?.getItem(SCOPE_KEY));
  } catch {
    return null;
  }
};
export function rememberScope(s: Scope, st: Store | null = localStore()): void {
  try {
    st?.setItem(SCOPE_KEY, s);
  } catch {
    /* kept for this visit only */
  }
}

/** The cards per column, in the given order, with each column's open hours. */
export function columns(cards: Task[]) {
  return STATES.map((s) => {
    const list = cards.filter((t) => stateKey(t.state) === s.k);
    return { ...s, cards: list, hours: list.reduce((n, t) => n + (t.hours || 0), 0) };
  });
}

/** "overdue", "today" or "" for a due date (YYYY-MM-DD) against today, local time. */
export function dueTone(due: string, state: string, now = new Date()): "overdue" | "today" | "" {
  if (!due || closed(state)) return "";
  const today = `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, "0")}-${String(now.getDate()).padStart(2, "0")}`;
  return due < today ? "overdue" : due === today ? "today" : "";
}

/** A pull request as a short label: "#142" from "#142", "142" or a pull URL. */
export function prLabel(pr: string): string {
  const m = /(?:pull\/|#|^)(\d+)\/?$/.exec(pr.trim());
  return m ? `#${m[1]}` : pr;
}

/** One history line from an op, in plain words. */
export function opLine(op: Pick<Op, "kind" | "body">, title: (id: string) => string = (id) => id): string {
  let b: Record<string, unknown> = {};
  try {
    b = JSON.parse(op.body || "{}") as Record<string, unknown>;
  } catch {
    /* a body that is not JSON reads as empty */
  }
  const s = (k: string) => (typeof b[k] === "string" ? (b[k] as string) : "");
  switch (op.kind.replace(/^OP_KIND_/, "")) {
    case "CREATE":
      return `Created${s("title") ? ` as “${s("title")}”` : ""}`;
    case "STATE": {
      const parts = [`Moved to ${stateName(s("state"))}`];
      if (s("pr")) parts.push(`with ${prLabel(s("pr"))}`);
      const ev = Array.isArray(b.add_evidence) ? b.add_evidence : Array.isArray(b.evidence) ? b.evidence : [];
      if (ev.length) parts.push(`with evidence “${String(ev[0])}”`);
      if (s("force_reason")) parts.push(`forced: ${s("force_reason")}`);
      else if (s("reason")) parts.push(`because ${s("reason")}`);
      return parts.join(", ");
    }
    case "SET": {
      const keys = Object.keys(b);
      return keys.length ? `Changed ${keys.map((k) => k.replace(/_on$/, "").replace(/_/g, " ")).join(", ")}` : "Changed";
    }
    case "MOVE":
      return s("parent_id") ? `Moved under ${title(s("parent_id"))}` : "Reordered";
    case "LINK":
      return `${linkWord(s("kind"))} ${title(s("to_id"))}`;
    case "UNLINK":
      return `No longer ${linkWord(s("kind")).toLowerCase()} ${title(s("to_id"))}`;
    case "COMMENT":
      return `Comment: ${s("text")}`;
    case "DELETE":
      return "Removed";
  }
  return op.kind;
}
const linkWord = (k: string) => (/relates/i.test(k) ? "Relates to" : /duplicates/i.test(k) ? "Duplicates" : "Needs");

/** What the plan view shows in place of a plan: the load error or the wait. Empty when there is a plan. */
export const planNote = (plan: Plan | null, err: string) => (plan ? "" : err ? `The plan did not load: ${err}` : "Planning the open tasks…");

/** Move a task next to a sibling. A lost race is retried once at the version the server names. Resolves to "" when
 *  moved, else the notice for the page (the caller puts the old order back). */
export async function moveSettled(t: Pick<Task, "id" | "title" | "version">, args: Omit<Place, "expected_version">): Promise<string> {
  let version = t.version;
  for (let i = 0; ; i++) {
    try {
      await moveTask(t.id, { expected_version: version, ...args });
      return "";
    } catch (e) {
      const v = conflictOf(e);
      if (v && i === 0) {
        version = v;
        continue;
      }
      return `${t.title} was not moved: ${e instanceof Error ? e.message : String(e)}`;
    }
  }
}
