// The Tasks page: this node's task tree (ahto.task.v1) as a board of six columns. A card moves by drag, by
// Alt+←/→ or from the inspector; every move goes through SetState, so the server's guards decide, and a refused
// move opens a dialog that says which guard and asks for what would meet it. The board follows the task log
// (WatchTasks): a change written by the CLI, an agent or another tab shows here without a reload.

import { cn } from "@inorbithr/ui/frame/cn";
import { CalendarDays, ChevronRight, Clock, FileCheck2, GitPullRequest, ListTree, ShieldAlert } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState, type DragEvent, type KeyboardEvent, type ReactNode } from "react";
import { agoText } from "../format.ts";
import { useNotifications } from "../notifications.tsx";
import { useNow } from "../pages.tsx";
import { Avatar, Dot, EYEBROW, Facts, FIELD, InspectorHead, KeyHint, Note, outlineButton, Pill, PICKED, primaryButton, ReadFailed, Seg, useHashQuery } from "../parts.tsx";
import { useDevMode } from "../devmode.ts";
import {
  closed,
  columns,
  defaultScope,
  emptyText,
  parseScope,
  rememberScope,
  storedScope,
  type Scope,
  conflictOf,
  moveSettled,
  planNote,
  connectTasks,
  dueTone,
  fieldGuards,
  getTask,
  guardText,
  listHistory,
  listNext,
  listTree,
  missText,
  opLine,
  planTasks,
  prLabel,
  refusalOf,
  reorderArgs,
  reordered,
  rollups,
  setState,
  siblingBeside,
  STATES,
  stateKey,
  stateName,
  type Guard,
  type Op,
  type Plan,
  type Refusal,
  type StateKey,
  type Task,
  type TaskView,
} from "../tasks.ts";
import { keepOpen, type Connect } from "../watch.ts";

const msg = (e: unknown) => (e instanceof Error ? e.message : String(e));
const toneOf = (s: string) => STATES.find((x) => x.k === stateKey(s))?.tone ?? "idle";
/** A person as the board shows them: the name, never an address. */
const who = (a: string) => a.split("@")[0];
const go = (id: string) => (location.hash = id ? `#/tasks/${encodeURIComponent(id)}` : "#/tasks");

export function TasksPage({ rest }: { rest: string }) {
  const g = useNotifications().gateway;
  const info = g.data?.info;
  if (!info) return g.error ? <ReadFailed title="The gateway is not answering" error={g.error} retry={g.reload} /> : <Note>Loading…</Note>;
  if (info.public)
    return (
      <Note>
        Tasks are the owner&apos;s own, so a public gateway does not serve them. Run <code className="font-mono">ahto serve</code> on your machine to
        see its task board.
      </Note>
    );
  return <Board scope={decodeURIComponent(rest.split("/")[0] ?? "")} />;
}

type Live = "connecting" | "live" | "retrying" | "polling";
type Dialog = { task: Task; to: StateKey; guards: Guard[]; refusal: Refusal | null; busy: boolean; error: string };

function Board({ scope }: { scope: string }) {
  const [tasks, setTasks] = useState<Task[] | null>(null);
  const [view, setView] = useState<TaskView | null>(null);
  const [next, setNext] = useState<Set<string>>(new Set());
  const [err, setErr] = useState("");
  const [tick, setTick] = useState(0);
  // The choice: the address (`?show=`) wins, then this browser's last choice, then what the tree looks like.
  const { params, set: setQuery } = useHashQuery();
  const [kept, setKept] = useState<Scope | null>(() => storedScope());
  const asked = parseScope(params.get("show")) ?? kept;
  const [layout, setLayout] = useState<"board" | "plan">("board");
  const [plan, setPlan] = useState<Plan | null>(null);
  const [picked, setPicked] = useState<Set<string>>(new Set());
  const [open, setOpen] = useState("");
  const [flash, setFlash] = useState<Set<string>>(new Set());
  const [live, setLive] = useState<Live>("connecting");
  const [dialog, setDialog] = useState<Dialog | null>(null);
  const [notice, setNotice] = useState("");
  const [dragId, setDragId] = useState("");
  const [over, setOver] = useState<StateKey | "">("");
  const seq = useRef(0);

  // Everything under the scope, the tasks ready to start, and the scope itself (its path and body).
  const load = useCallback(async () => {
    const n = ++seq.current;
    try {
      const [all, nx, v, pl] = await Promise.all([
        listTree(scope),
        listNext(scope),
        scope ? getTask(scope) : Promise.resolve(null),
        layout === "plan" ? planTasks(scope) : Promise.resolve(null),
      ]);
      if (n !== seq.current) return;
      setTasks(all);
      setPlan(pl);
      setNext(new Set(nx.map((t) => t.id)));
      setView(v);
      setErr("");
      setTick((x) => x + 1);
    } catch (e) {
      if (n === seq.current) setErr(msg(e));
    }
  }, [scope, layout]);

  useEffect(() => {
    setTasks(null);
    setOpen("");
    setPicked(new Set());
    void load();
  }, [load]);

  // The live board: each op in the task log reloads (debounced) and flashes the task it touched. After a drop
  // the board reloads once the watch is open again, so nothing written meanwhile is missed. A gateway that does
  // not serve the watch is read every 5 s instead.
  useEffect(() => {
    let soon: ReturnType<typeof setTimeout> | undefined;
    let poll: ReturnType<typeof setInterval> | undefined;
    let down = false;
    const reloadSoon = () => {
      clearTimeout(soon);
      soon = setTimeout(() => void load(), 150);
    };
    const connect: Connect<Op> = (on, fail) => {
      // The stream says nothing until a task changes: a watch that has not failed for 800 ms is open.
      const opened = setTimeout(() => {
        setLive("live");
        if (down) {
          down = false;
          void load();
        }
      }, 800);
      const close = connectTasks(on, (e) => {
        clearTimeout(opened);
        fail(e);
      });
      return () => {
        clearTimeout(opened);
        close();
      };
    };
    setLive("connecting");
    const stop = keepOpen(
      connect,
      (op) => {
        reloadSoon();
        setFlash((f) => new Set(f).add(op.task_id));
        setTimeout(
          () =>
            setFlash((f) => {
              const n = new Set(f);
              n.delete(op.task_id);
              return n;
            }),
          1400,
        );
      },
      {
        onState: (s) => {
          if (s === "retrying") down = true;
          setLive(s);
        },
        onUnserved: () => {
          setLive("polling");
          poll = setInterval(() => void load(), 5000);
        },
      },
    );
    return () => {
      stop();
      clearTimeout(soon);
      clearInterval(poll);
    };
  }, [load]);

  const mode: Scope = asked ?? (tasks ? defaultScope(tasks, scope) : "children");
  const setMode = useCallback(
    (m: Scope) => {
      rememberScope(m);
      setKept(m);
      if (params.has("show")) setQuery({ show: m });
    },
    [params, setQuery],
  );
  const byId = useMemo(() => new Map((tasks ?? []).map((t) => [t.id, t])), [tasks]);
  const title = useCallback((id: string) => byId.get(id)?.title ?? view?.path.find((p) => p.id === id)?.title ?? id, [byId, view]);
  const rolls = useMemo(() => rollups(tasks ?? []), [tasks]);
  const shown = useMemo(() => (tasks ?? []).filter((t) => mode === "tree" || t.parent_id === scope), [tasks, mode, scope]);
  const labelCounts = useMemo(() => {
    const m = new Map<string, number>();
    for (const t of shown) for (const l of t.labels) m.set(l, (m.get(l) ?? 0) + 1);
    return [...m].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]));
  }, [shown]);
  const cards = useMemo(() => (picked.size ? shown.filter((t) => t.labels.some((l) => picked.has(l))) : shown), [shown, picked]);
  const cols = useMemo(() => columns(cards), [cards]);

  // A move: the guards known up front open the dialog; otherwise the server is asked, and what it refuses opens
  // the dialog with its guard. A lost race (someone moved it first) is tried once more on the version it is at.
  const tryMove = useCallback(
    async (t: Task, to: StateKey) => {
      if (stateKey(t.state) === to) return;
      setNotice("");
      const fg = fieldGuards(t, to);
      if (fg.length) {
        setDialog({ task: t, to, guards: fg, refusal: null, busy: false, error: "" });
        return;
      }
      const before = tasks;
      setTasks((ts) => ts?.map((x) => (x.id === t.id ? { ...x, state: `STATE_${to.toUpperCase()}` } : x)) ?? ts);
      let version = t.version;
      for (let i = 0; i < 2; i++) {
        try {
          await setState(t.id, { expected_version: version, state: to });
          void load();
          return;
        } catch (e) {
          const r = refusalOf(e);
          const v = conflictOf(e);
          if (v && i === 0) {
            version = v;
            continue;
          }
          setTasks(before);
          if (r) setDialog({ task: { ...t, version }, to, guards: [r.guard], refusal: r, busy: false, error: "" });
          else setNotice(`${t.title} was not moved: ${msg(e)}`);
          return;
        }
      }
    },
    [tasks, load],
  );

  const step = (t: Task, dir: -1 | 1) => {
    const i = STATES.findIndex((s) => s.k === stateKey(t.state)) + dir;
    if (i >= 0 && i < STATES.length) void tryMove(t, STATES[i].k);
  };

  // Order inside a column: the card goes next to a sibling (MoveTask with before_id or after_id), so its rank
  // changes and every other view reads the same order. The column shows it at once and the server has the last word.
  const place = useCallback(
    async (t: Task, overId: string) => {
      const col = (tasks ?? []).filter((x) => stateKey(x.state) === stateKey(t.state) && (mode === "tree" || x.parent_id === scope) && (!picked.size || x.labels.some((l) => picked.has(l))));
      const args = reorderArgs(col, t.id, overId);
      if (!args) return;
      setNotice("");
      const before = tasks;
      setTasks((ts) => {
        if (!ts) return ts;
        const order = reordered(ts.filter((x) => x.parent_id === t.parent_id), t.id, args);
        let i = 0;
        return ts.map((x) => (x.parent_id === t.parent_id ? order[i++] : x));
      });
      const failed = await moveSettled(t, args);
      if (failed) {
        setTasks(before);
        setNotice(failed);
        return;
      }
      void load();
    },
    [tasks, mode, scope, picked, load],
  );

  const nudge = (t: Task, dir: -1 | 1) => {
    const col = cards.filter((x) => stateKey(x.state) === stateKey(t.state));
    const over = siblingBeside(col, t.id, dir);
    if (over) void place(t, over);
  };

  const onDrop = (e: DragEvent, to: StateKey) => {
    e.preventDefault();
    setOver("");
    const t = byId.get(e.dataTransfer.getData("text/plain") || dragId);
    setDragId("");
    if (!t) return;
    const onto = byId.get((e.target as HTMLElement).closest<HTMLElement>("[data-card]")?.dataset.card ?? "");
    if (onto && stateKey(t.state) === to) void place(t, onto.id);
    else void tryMove(t, to);
  };

  const head = view?.task;
  const done = cards.filter((t) => stateKey(t.state) === "done").length;
  const ready = cards.filter((t) => next.has(t.id)).length;
  const hours = cards.filter((t) => !closed(t.state)).reduce((n, t) => n + (t.hours || 0), 0);

  return (
    <div className="relative flex h-full min-h-0 flex-col max-md:overflow-y-auto">
      <main className="flex min-w-0 flex-1 flex-col md:overflow-hidden">
        <div className="flex min-h-0 w-full flex-1 flex-col gap-3.5 px-4 py-4 lg:px-6 lg:py-5">
          <div className="flex shrink-0 flex-wrap items-start justify-between gap-x-6 gap-y-2">
            <div className="min-w-0">
              <h1 className="text-[20px] leading-tight font-semibold tracking-[-0.01em]">{head ? head.title : "Tasks"}</h1>
              <p id="lede" className="text-muted-foreground mt-1 max-w-[760px] text-[13px] leading-[1.5]">
                {head?.body ||
                  "Every task on this node. Moving a card runs the same guards as ahto task state and is written to the task log; changes from the CLI, an agent or another tab show up here as they happen."}
              </p>
            </div>
            <div className="flex shrink-0 flex-wrap items-center gap-1.5">
              <LivePill live={live} />
              <Pill>
                <Dot tone="ok" /> {done} done
              </Pill>
              <Pill tone="info" title="Open, and every task it depends on is done or dropped">
                {ready} ready to start
              </Pill>
              <Pill title="The estimates of the open cards shown">{hours}h estimated</Pill>
            </div>
          </div>

          <div className="flex shrink-0 flex-wrap items-center gap-x-3 gap-y-2">
            <nav id="crumbs" aria-label="Where on the tree" className="flex min-w-0 flex-wrap items-center gap-1 text-[12.5px]">
              {[{ id: "", title: "All tasks" }, ...(view?.path ?? []), ...(head ? [head] : [])].map((c, i, all) => {
                const last = i === all.length - 1;
                return (
                  <span key={c.id || "root"} className="flex items-center gap-1">
                    {i ? <ChevronRight aria-hidden className="text-muted-foreground/60 size-3" /> : null}
                    <button
                      type="button"
                      aria-current={last ? "page" : undefined}
                      onClick={() => !last && go(c.id)}
                      className={cn(
                        "rounded-md px-1.5 py-0.5 transition-colors",
                        last ? "text-foreground font-medium" : "text-muted-foreground hover:bg-accent hover:text-foreground",
                      )}
                    >
                      {c.title}
                    </button>
                  </span>
                );
              })}
            </nav>
            <span aria-hidden className="bg-border hidden h-4 w-px sm:block" />
            <div id="layout">
              <Seg label="View" value={layout} onChange={setLayout} options={[["board", "Board", { title: "Six columns, one per state" }], ["plan", "Plan", { title: "The open tasks laid out by day, as PlanTasks orders them" }]]} />
            </div>
            <div id="mode" hidden={layout === "plan"}>
              <Seg
                label="Which tasks"
                value={mode}
                onChange={setMode}
                options={[
                  ["children", "Children", { title: "The tasks one level down" }],
                  ["tree", "Whole subtree", { title: "Every task below, at every level" }],
                ]}
              />
            </div>
            {labelCounts.length && layout === "board" ? (
              <div id="labels" className="flex min-w-0 flex-wrap items-center gap-1.5">
                {labelCounts.map(([l, n]) => {
                  const on = picked.has(l);
                  return (
                    <button
                      key={l}
                      type="button"
                      aria-pressed={on}
                      onClick={() =>
                        setPicked((p) => {
                          const s = new Set(p);
                          if (on) s.delete(l);
                          else s.add(l);
                          return s;
                        })
                      }
                      className={cn(
                        "inline-flex h-7 items-center gap-1.5 rounded-full border px-2.5 text-[12px] transition-colors",
                        on ? PICKED : "text-muted-foreground hover:text-foreground bg-background",
                      )}
                    >
                      {l}
                      <span className="font-mono text-[11px] tabular-nums opacity-70">{n}</span>
                    </button>
                  );
                })}
                {picked.size ? (
                  <button type="button" onClick={() => setPicked(new Set())} className="text-muted-foreground hover:text-foreground px-1 text-[12px] underline-offset-2 hover:underline">
                    Clear
                  </button>
                ) : null}
              </div>
            ) : null}
          </div>

          {notice ? (
            <p role="status" className="text-destructive shrink-0 text-[12.5px]">
              {notice}
            </p>
          ) : null}

          {err && !tasks ? (
            <ReadFailed title="Could not read the tasks" error={err} retry={() => void load()} />
          ) : !tasks ? (
            <Note>Loading the tasks…</Note>
          ) : !tasks.length && !scope ? (
            <Note>
              No tasks yet. Add one with <code className="font-mono">ahto task add &quot;title&quot;</code>; it shows up here as soon as it is written.
            </Note>
          ) : layout === "plan" ? (
            <PlanView plan={plan} err={err} open={open} onOpen={setOpen} />
          ) : (
            <div className="@container md:min-h-0 md:flex-1">
              <div className="grid grid-cols-1 items-start gap-3 @min-[36rem]:grid-cols-2 @min-[54rem]:grid-cols-3 @min-[72rem]:grid-cols-6 md:h-full md:auto-rows-[minmax(0,1fr)]">
                {cols.map((c) => (
                  <section
                    key={c.k}
                    data-col={c.k}
                    aria-label={c.name}
                    className={cn("bg-muted/30 flex max-h-full min-h-0 min-w-0 flex-col rounded-xl border max-md:max-h-[70dvh]", over === c.k && "drop-on")}
                    onDragOver={(e) => {
                      if (!dragId) return;
                      e.preventDefault();
                      e.dataTransfer.dropEffect = "move";
                      if (over !== c.k) setOver(c.k);
                    }}
                    onDragLeave={(e) => {
                      if (!e.currentTarget.contains(e.relatedTarget as Node)) setOver("");
                    }}
                    onDrop={(e) => onDrop(e, c.k)}
                  >
                    <header className="flex shrink-0 items-center gap-2 px-3 pt-2.5 pb-2">
                      <Dot tone={c.tone} />
                      <h2 className="text-[13px] font-semibold">{c.name}</h2>
                      <span className="text-muted-foreground font-mono text-[11.5px] tabular-nums">{c.cards.length}</span>
                      {c.hours ? <span className="text-muted-foreground ml-auto font-mono text-[11px]">{c.hours}h</span> : null}
                    </header>
                    <div data-drop={c.k} className="scroll-thin flex min-h-10 flex-1 flex-col gap-2 overflow-y-auto rounded-b-xl px-2 pb-2">
                      {c.cards.length ? (
                        c.cards.map((t) => (
                          <Card
                            key={t.id}
                            t={t}
                            parent={mode === "tree" && t.parent_id !== scope ? title(t.parent_id) : ""}
                            roll={rolls.get(t.id)}
                            open={open === t.id}
                            flash={flash.has(t.id)}
                            dragging={dragId === t.id}
                            onOpen={() => setOpen(t.id)}
                            onDrill={() => go(t.id)}
                            onStep={(d) => step(t, d)}
                            onNudge={(d) => nudge(t, d)}
                            onDrag={(on) => setDragId(on ? t.id : "")}
                          />
                        ))
                      ) : (
                        <Empty text={emptyText(mode === "children" && !picked.size ? tasks : [], scope, c.k)} onDeeper={() => setMode("tree")} />
                      )}
                    </div>
                  </section>
                ))}
              </div>
            </div>
          )}

          {layout === "board" ? (
            <div id="hints" className="text-muted-foreground flex shrink-0 flex-wrap items-center gap-x-4 gap-y-1 text-[11.5px] max-md:hidden">
              <span className="inline-flex items-center gap-1.5">
                <KeyHint combo="drag" /> a card to another column
              </span>
              <span className="inline-flex items-center gap-1.5">
                <KeyHint combo="↩" /> opens the task
              </span>
              <span className="inline-flex items-center gap-1.5">
                <KeyHint combo="⌥← or ⌥→" /> moves it a column
              </span>
              <span className="inline-flex items-center gap-1.5">
                <KeyHint combo="⌥↑ or ⌥↓" /> moves it up or down its column
              </span>
              <span className="inline-flex items-center gap-1.5">
                <KeyHint combo="Esc" /> closes
              </span>
            </div>
          ) : null}
        </div>
      </main>

      <Inspector id={open} tick={tick} title={title} onClose={() => setOpen("")} onOpen={setOpen} onMove={tryMove} />

      {dialog ? (
        <GuardDialog
          d={dialog}
          title={title}
          stateOf={(id) => byId.get(id)?.state ?? ""}
          onClose={() => setDialog(null)}
          onSubmit={async (f) => {
            setDialog({ ...dialog, busy: true, error: "" });
            try {
              await setState(dialog.task.id, { expected_version: dialog.task.version, state: dialog.to, ...f });
              setDialog(null);
              void load();
            } catch (e) {
              const r = refusalOf(e);
              const v = conflictOf(e);
              if (r) setDialog({ ...dialog, guards: [...new Set([...dialog.guards, r.guard])], refusal: r, busy: false, error: "" });
              else if (v) setDialog({ ...dialog, task: { ...dialog.task, version: v }, busy: false, error: "It changed meanwhile; check it and move again." });
              else setDialog({ ...dialog, busy: false, error: msg(e) });
            }
          }}
        />
      ) : null}
    </div>
  );
}

function LivePill({ live }: { live: Live }) {
  const [tone, text, why]: [Parameters<typeof Pill>[0]["tone"], string, string] =
    live === "live"
      ? ["live", "Live", "Following the task log: changes from the CLI, agents and other tabs show here as they are written"]
      : live === "polling"
        ? ["muted", "Every 5 s", "This gateway does not stream the task log, so the board reads it every 5 seconds"]
        : live === "retrying"
          ? ["warn", "Reconnecting", "The task log stream dropped; the board reloads once it is back"]
          : ["muted", "Connecting", "Opening the task log stream"];
  return (
    <Pill tone={tone} title={why}>
      <Dot tone={live === "live" ? "running" : live === "retrying" ? "warn" : "idle"} /> {text}
    </Pill>
  );
}

function Card({
  t,
  parent,
  roll,
  open,
  flash,
  dragging,
  onOpen,
  onDrill,
  onStep,
  onNudge,
  onDrag,
}: {
  t: Task;
  parent: string;
  roll?: { total: number; closed: number; done: number };
  open: boolean;
  flash: boolean;
  dragging: boolean;
  onOpen: () => void;
  onDrill: () => void;
  onStep: (dir: -1 | 1) => void;
  onNudge: (dir: -1 | 1) => void;
  onDrag: (on: boolean) => void;
}) {
  const now = useNow(60_000);
  const k = stateKey(t.state);
  const due = dueTone(t.due_on, t.state, new Date(now));
  const key = (e: KeyboardEvent) => {
    if (e.target !== e.currentTarget) return;
    if (e.key === "Enter") {
      e.preventDefault();
      onOpen();
    } else if (e.altKey && (e.key === "ArrowLeft" || e.key === "ArrowRight")) {
      e.preventDefault();
      onStep(e.key === "ArrowLeft" ? -1 : 1);
    } else if (e.altKey && (e.key === "ArrowUp" || e.key === "ArrowDown")) {
      e.preventDefault();
      onNudge(e.key === "ArrowUp" ? -1 : 1);
    }
  };
  return (
    <article
      data-card={t.id}
      draggable
      tabIndex={0}
      aria-label={`${t.title}, ${stateName(t.state)}`}
      onClick={onOpen}
      onKeyDown={key}
      onDragStart={(e) => {
        e.dataTransfer.setData("text/plain", t.id);
        e.dataTransfer.effectAllowed = "move";
        onDrag(true);
      }}
      onDragEnd={() => onDrag(false)}
      className={cn(
        "group bg-card text-card-foreground hover:border-foreground/20 focus-visible:ring-ring/50 relative shrink-0 cursor-grab rounded-lg border p-3 shadow-xs transition-[border-color,box-shadow] outline-none focus-visible:ring-[3px] active:cursor-grabbing",
        flash && "step-in",
        open && "ring-ring/50 ring-[3px]",
        dragging && "dragging",
      )}
    >
      {parent ? <div className="text-muted-foreground mb-1 truncate text-[11px]">{parent}</div> : null}
      <h3 className={cn("text-[13px] leading-snug font-medium text-pretty", k === "dropped" && "text-muted-foreground line-through")}>{t.title}</h3>
      {t.labels.length ? (
        <div className="mt-2 flex flex-wrap gap-1">
          {t.labels.map((l) => (
            <Pill key={l} square>
              {l}
            </Pill>
          ))}
        </div>
      ) : null}
      {roll?.total ? (
        <button
          type="button"
          title="Open its subtasks as a board"
          onClick={(e) => {
            e.stopPropagation();
            onDrill();
          }}
          className="hover:bg-accent -mx-1 mt-2 flex w-[calc(100%+0.5rem)] items-center gap-2 rounded-md px-1 py-1 text-left"
        >
          <ListTree aria-hidden className="text-muted-foreground size-3.5 shrink-0" />
          <span className="bg-muted relative h-1.5 flex-1 overflow-hidden rounded-full">
            <span className="bg-success absolute inset-y-0 left-0 rounded-full" style={{ width: `${(roll.done / roll.total) * 100}%` }} />
          </span>
          <span className="text-muted-foreground font-mono text-[11px] tabular-nums">
            {roll.done}/{roll.total}
          </span>
        </button>
      ) : null}
      {t.size || t.hours || t.due_on || t.pr || t.evidence.length || t.assignee ? (
        <div className="text-muted-foreground mt-2.5 flex flex-wrap items-center gap-x-2.5 gap-y-1.5 text-[11.5px] [&_svg]:size-3">
          {t.size ? (
            <span className="font-mono text-[10.5px] uppercase" title="Size">
              {t.size}
            </span>
          ) : null}
          {t.hours ? (
            <span className="inline-flex items-center gap-1" title="Estimate">
              <Clock aria-hidden /> {t.hours}h
            </span>
          ) : null}
          {t.due_on ? (
            <span
              className={cn("inline-flex items-center gap-1", due === "overdue" && "text-destructive", due === "today" && "text-warning")}
              title={due === "overdue" ? `Overdue: due ${t.due_on}` : due === "today" ? "Due today" : `Due ${t.due_on}`}
            >
              <CalendarDays aria-hidden /> {t.due_on.slice(5)}
            </span>
          ) : null}
          {t.pr ? (
            <span className="text-[var(--tone-blue)] inline-flex items-center gap-1" title={`Pull request ${t.pr}`}>
              <GitPullRequest aria-hidden /> {prLabel(t.pr)}
            </span>
          ) : null}
          {t.evidence.length ? (
            <span className="inline-flex items-center gap-1" title={t.evidence.join("\n")}>
              <FileCheck2 aria-hidden /> {t.evidence.length}
            </span>
          ) : null}
          {t.assignee ? (
            <span className="ml-auto">
              <Avatar name={who(t.assignee)} size={20} />
            </span>
          ) : null}
        </div>
      ) : null}
    </article>
  );
}

/** The plan: what PlanTasks lays out day by day (the same reader as ahto task plan), with what cannot fit above it. */
function PlanView({ plan, err, open, onOpen }: { plan: Plan | null; err: string; open: string; onOpen: (id: string) => void }) {
  if (!plan) return <Note>{planNote(plan, err)}</Note>;
  if (!plan.days.length && !plan.misses.length) return <Note>Nothing open to plan. Tasks that are done or dropped are left out.</Note>;
  const row = (key: string, id: string, text: ReactNode, aside: ReactNode) => (
    <li key={key}>
      <button
        type="button"
        data-plan-task={id}
        onClick={() => onOpen(id)}
        className={cn("hover:bg-accent flex w-full items-baseline gap-3 rounded-md px-2 py-1.5 text-left text-[13px]", open === id && "bg-accent")}
      >
        <span className="min-w-0 flex-1 truncate">{text}</span>
        <span className="text-muted-foreground shrink-0 font-mono text-[11.5px] tabular-nums">{aside}</span>
      </button>
    </li>
  );
  return (
    <div id="plan" className="scroll-thin flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto">
      <p className="text-muted-foreground text-[12.5px]">
        {plan.planned} planned{plan.unestimated ? `, ${plan.unestimated} without hours` : ""}
        {plan.ends_on ? `, ends ${plan.ends_on}` : ""}
      </p>
      {plan.truncated ? <p data-plan="truncated" className="text-destructive text-[12.5px]">The plan is cut short: only the first days are shown.</p> : null}
      {plan.misses.length ? (
        <section aria-label="Cannot fit" data-plan="misses" className="bg-muted/30 rounded-xl border px-3 py-2.5">
          <h2 className="text-destructive text-[13px] font-semibold">Cannot fit ({plan.misses.length})</h2>
          <ul>{plan.misses.map((m) => row(m.task.id, m.task.id, m.task.title, [m.due_on && `due ${m.due_on}`, missText(m)].filter(Boolean).join(" · ")))}</ul>
        </section>
      ) : null}
      {plan.days.map((d) => (
        <section key={d.day} aria-label={d.day} data-plan-day={d.day} className="bg-muted/30 rounded-xl border px-3 py-2.5">
          <header className="flex items-baseline gap-2">
            <h2 className="text-[13px] font-semibold">{d.day}</h2>
            <span className="text-muted-foreground ml-auto font-mono text-[11px]">{d.hours}h</span>
          </header>
          <ul>{d.items.map((i) => row(`${d.day}${i.task_id}`, i.task_id, i.title, `${i.hours}h${i.ends ? " · ends" : ""}${i.due_on ? ` · due ${i.due_on.slice(5)}` : ""}`))}</ul>
        </section>
      ))}
    </div>
  );
}

/** The task beside the board: its state as six buttons (a move, with the same guards), its facts, what it needs,
 *  its subtasks and its history. It reads again on every reload of the board, so it follows the task log too. */
function Inspector({
  id,
  tick,
  title,
  onClose,
  onOpen,
  onMove,
}: {
  id: string;
  tick: number;
  title: (id: string) => string;
  onClose: () => void;
  onOpen: (id: string) => void;
  onMove: (t: Task, to: StateKey) => Promise<void>;
}) {
  const dev = useDevMode();
  const [v, setV] = useState<TaskView | null>(null);
  const [ops, setOps] = useState<Op[]>([]);
  const [err, setErr] = useState("");
  const box = useRef<HTMLElement>(null);

  useEffect(() => {
    if (!id) {
      setV(null);
      return;
    }
    let gone = false;
    Promise.all([getTask(id), listHistory(id)]).then(
      ([tv, h]) => {
        if (gone) return;
        setV(tv);
        setOps(h);
        setErr("");
      },
      (e) => !gone && setErr(msg(e)),
    );
    return () => {
      gone = true;
    };
  }, [id, tick]);

  // A press outside the inspector, a card and the dialog closes it.
  useEffect(() => {
    if (!id) return;
    const away = (e: MouseEvent) => {
      const t = e.target as Element | null;
      if (!t || box.current?.contains(t) || t.closest("[data-card], [role=dialog]")) return;
      onClose();
    };
    document.addEventListener("mousedown", away);
    return () => document.removeEventListener("mousedown", away);
  }, [id, onClose]);

  const t = v?.task.id === id ? v.task : null;
  const k = t ? stateKey(t.state) : "backlog";
  const r = v?.rollup;
  return (
    <aside
      id="inspector"
      ref={box}
      aria-label="Task"
      className={cn(
        "bg-card scroll-thin absolute inset-y-0 right-0 z-40 w-[min(400px,100vw)] flex-col overflow-y-auto border-l shadow-xl",
        id ? "flex" : "hidden",
      )}
    >
      <InspectorHead title="Task" onClose={onClose} />
      {!t ? (
        <Note>{err ? `The task did not load: ${err}` : "Loading…"}</Note>
      ) : (
        <div className="flex flex-col gap-5 p-4">
          <div>
            {v?.path.length ? (
              <div className="text-muted-foreground mb-1 flex flex-wrap items-center gap-1 text-[12px]">
                {v.path.map((p, i) => (
                  <span key={p.id} className="flex items-center gap-1">
                    {i ? <ChevronRight aria-hidden className="size-3 opacity-60" /> : null}
                    <button type="button" className="hover:text-foreground" onClick={() => onOpen(p.id)}>
                      {p.title}
                    </button>
                  </span>
                ))}
              </div>
            ) : null}
            <h2 className="text-[17px] leading-snug font-semibold tracking-[-0.01em]">{t.title}</h2>
            {t.body ? <p className="text-muted-foreground mt-1.5 text-[13px] leading-[1.5] whitespace-pre-wrap">{t.body}</p> : null}
          </div>

          <div role="radiogroup" aria-label="State" className="bg-muted/40 flex w-full flex-wrap rounded-lg border p-0.5">
            {STATES.map((s) => (
              <button
                key={s.k}
                type="button"
                role="radio"
                aria-checked={k === s.k}
                onClick={() => void onMove(t, s.k)}
                className={cn(
                  "flex h-7 flex-1 items-center justify-center gap-1.5 rounded-md px-2 text-[12px] whitespace-nowrap transition-colors",
                  k === s.k ? "bg-background text-foreground shadow-xs" : "text-muted-foreground hover:text-foreground",
                )}
              >
                {k === s.k ? <Dot tone={s.tone} /> : null}
                {s.name}
              </button>
            ))}
          </div>

          <Facts
            rows={[
              ["ID", t.id],
              ...(t.size ? ([["Size", t.size.toUpperCase()]] as [string, ReactNode][]) : []),
              ...(t.hours ? ([["Hours", `${t.hours}h`]] as [string, ReactNode][]) : []),
              ...(t.start_on ? ([["Starts", t.start_on]] as [string, ReactNode][]) : []),
              ...(t.due_on ? ([["Due", t.due_on]] as [string, ReactNode][]) : []),
              ...(t.assignee ? ([["Assignee", who(t.assignee)]] as [string, ReactNode][]) : []),
              ...(t.repository_id ? ([["Repository", t.repository_id]] as [string, ReactNode][]) : []),
              ...(t.pr ? ([["Pull request", prLabel(t.pr)]] as [string, ReactNode][]) : []),
              ...(r?.total
                ? ([
                    [
                      "Subtree",
                      `${r.done} done, ${r.dropped} dropped of ${r.total}${r.hours ? `, ${r.hours}h` : ""}${r.latest_due_on ? `, last due ${r.latest_due_on}` : ""}`,
                    ],
                  ] as [string, ReactNode][])
                : []),
              ...(dev ? ([["Version", t.version]] as [string, ReactNode][]) : []),
            ]}
          />

          {t.acceptance.length ? (
            <Section title="Acceptance">
              <ul className="list-disc space-y-1 pl-4 text-[12.5px]">
                {t.acceptance.map((a, i) => (
                  <li key={i}>{a}</li>
                ))}
              </ul>
            </Section>
          ) : null}
          {t.evidence.length ? (
            <Section title="Evidence">
              <ul className="space-y-1 text-[12.5px]">
                {t.evidence.map((a, i) => (
                  <li key={i} className="flex items-start gap-1.5">
                    <FileCheck2 aria-hidden className="text-success mt-0.5 size-3.5 shrink-0" />
                    <span className="break-words">{a}</span>
                  </li>
                ))}
              </ul>
            </Section>
          ) : null}
          {v?.links.length ? (
            <Section title="Links">
              <div className="-mx-2">
                {v.links.map((l) => {
                  const other = l.from_id === id ? l.to_id : l.from_id;
                  const word = /relates/i.test(l.kind) ? "relates to" : /duplicates/i.test(l.kind) ? "duplicates" : l.from_id === id ? "needs" : "needed by";
                  return (
                    <button key={`${l.from_id}-${l.to_id}-${l.kind}`} type="button" onClick={() => onOpen(other)} className="hover:bg-accent flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-[12.5px]">
                      <span className="text-muted-foreground w-20 shrink-0 font-mono text-[10.5px]">{word}</span>
                      <Dot tone={toneOf(l.state)} title={stateName(l.state)} />
                      <span className="min-w-0 flex-1 truncate">{l.title || title(other)}</span>
                    </button>
                  );
                })}
              </div>
            </Section>
          ) : null}
          {v?.children.length ? (
            <Section
              title={`Subtasks ${v.children.filter((c) => stateKey(c.state) === "done").length}/${v.children.length}`}
              action={
                <button type="button" className={cn(outlineButton, "h-7 px-2.5 text-[12px]")} onClick={() => go(t.id)}>
                  Open as a board
                </button>
              }
            >
              <div className="-mx-2">
                {v.children.map((c) => (
                  <button key={c.id} type="button" onClick={() => onOpen(c.id)} className="hover:bg-accent flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-[12.5px]">
                    <Dot tone={toneOf(c.state)} title={stateName(c.state)} />
                    <span className={cn("min-w-0 flex-1 truncate", stateKey(c.state) === "dropped" && "text-muted-foreground line-through")}>{c.title}</span>
                  </button>
                ))}
              </div>
            </Section>
          ) : null}
          {ops.length ? (
            <Section title="History">
              <ol className="space-y-2 border-l pl-3 text-[12.5px]">
                {ops.map((o) => (
                  <li key={o.op_id}>
                    <div>{opLine(o, title)}</div>
                    <time className="text-muted-foreground font-mono text-[11.5px]" dateTime={o.at} title={o.at}>
                      {agoText(Date.parse(o.at))}
                    </time>
                  </li>
                ))}
              </ol>
            </Section>
          ) : null}
        </div>
      )}
    </aside>
  );
}

/** An empty column: why, when its tasks sit one level down, and a way in. */
function Empty({ text, onDeeper }: { text: { text: string; deeper: boolean }; onDeeper: () => void }) {
  const cls = "text-muted-foreground/80 rounded-lg border border-dashed px-2 py-2 text-center text-[12px]";
  return text.deeper ? (
    <button type="button" title="Show every level" onClick={onDeeper} className={cn(cls, "hover:bg-accent hover:text-foreground w-full [overflow-wrap:anywhere]")}>
      {text.text}
    </button>
  ) : (
    <p className={cls}>{text.text}</p>
  );
}

function Section({ title, action, children }: { title: string; action?: ReactNode; children: ReactNode }) {
  return (
    <section>
      <div className="mb-2 flex items-center justify-between gap-2">
        <h3 className={EYEBROW}>{title}</h3>
        {action}
      </div>
      {children}
    </section>
  );
}

const GUARD_NAME: Record<Guard, string> = {
  dependencies_done: "Dependencies",
  open_children: "Open subtasks",
  evidence: "Evidence",
  reason: "Reason",
};

/** A move a guard stops: which guard, the tasks in the way, and the fields that meet it. A guard the server
 *  checks (dependencies, open subtasks) is met only by a force reason, which the task's history keeps. */
function GuardDialog({
  d,
  title,
  stateOf,
  onClose,
  onSubmit,
}: {
  d: Dialog;
  title: (id: string) => string;
  stateOf: (id: string) => string;
  onClose: () => void;
  onSubmit: (f: { evidence?: string[]; pr?: string; reason?: string; force_reason?: string }) => void;
}) {
  const [evidence, setEvidence] = useState("");
  const [pr, setPr] = useState("");
  const [reason, setReason] = useState("");
  const [force, setForce] = useState("");
  const first = useRef<HTMLInputElement>(null);
  useEffect(() => first.current?.focus(), []);
  useEffect(() => {
    const esc = (e: globalThis.KeyboardEvent) => e.key === "Escape" && onClose();
    addEventListener("keydown", esc);
    return () => removeEventListener("keydown", esc);
  }, [onClose]);

  const server = d.guards.filter((g) => g === "dependencies_done" || g === "open_children");
  const forceable = server.length > 0 && d.refusal?.forceable !== false;
  const met = (g: Guard) =>
    g === "evidence"
      ? !!(evidence.trim() || pr.trim() || d.task.evidence.length || d.task.pr)
      : g === "reason"
        ? !!(reason.trim() || force.trim())
        : forceable && !!force.trim();
  const unmet = d.guards.filter((g) => !met(g));
  const why = unmet.length
    ? `Still refused by ${unmet.map((g) => GUARD_NAME[g].toLowerCase()).join(" and ")}.`
    : force.trim()
      ? "Forced: the guards above are skipped and named in the history."
      : "Every guard is met.";
  const showEvidence = d.to === "done";

  return (
    <div id="dialog" className="fixed inset-0 z-50 grid place-items-center bg-black/35 p-4" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <form
        role="dialog"
        aria-modal="true"
        aria-labelledby="dialog-title"
        className="bg-background step-in flex max-h-[calc(100dvh-2rem)] w-full max-w-md flex-col gap-4 overflow-y-auto rounded-xl border p-4 shadow-lg"
        onSubmit={(e) => {
          e.preventDefault();
          if (unmet.length || d.busy) return;
          onSubmit({
            evidence: evidence.trim() ? [evidence.trim()] : undefined,
            pr: pr.trim() || undefined,
            reason: reason.trim() || undefined,
            force_reason: force.trim() || undefined,
          });
        }}
      >
        <div className="flex items-start gap-2.5">
          <ShieldAlert aria-hidden className="text-warning mt-0.5 size-4 shrink-0" />
          <div className="min-w-0">
            <h2 id="dialog-title" className="text-[15px] font-semibold">
              Move to {stateName(d.to)}
            </h2>
            <p className="text-muted-foreground truncate text-[12.5px]">{d.task.title}</p>
          </div>
        </div>

        <div className="flex flex-col gap-2">
          {d.guards.map((g) => {
            const ids = g === d.refusal?.guard ? d.refusal.taskIds : [];
            return (
              <div key={g} className="rounded-lg border p-2.5">
                <div className="flex items-center gap-2">
                  <Pill tone={met(g) ? "live" : "bad"}>{GUARD_NAME[g]}</Pill>
                  <span className="text-[12.5px]">{(guardText(g, d.task.state, ids.length) as string | undefined) ?? d.refusal?.message}</span>
                </div>
                {ids.length ? (
                  <ul className="mt-2 space-y-1 text-[12.5px]">
                    {ids.map((x) => (
                      <li key={x} className="flex items-center gap-2">
                        <Dot tone={toneOf(stateOf(x))} title={stateName(stateOf(x))} />
                        <span className="min-w-0 truncate">{title(x)}</span>
                      </li>
                    ))}
                  </ul>
                ) : null}
              </div>
            );
          })}
        </div>

        <div className="flex flex-col gap-3">
          {showEvidence ? (
            <>
              <Field label="Evidence" hint="what proves it is done">
                <input ref={first} className={FIELD} value={evidence} onChange={(e) => setEvidence(e.target.value)} placeholder="merged as 4ed4c3e" />
              </Field>
              <Field label="Pull request">
                <input className={cn(FIELD, "font-mono")} value={pr} onChange={(e) => setPr(e.target.value)} placeholder="org/repo#123" />
              </Field>
            </>
          ) : null}
          <Field label="Reason" hint={d.guards.includes("reason") ? undefined : "optional, kept in the history"}>
            <input ref={showEvidence ? undefined : first} className={FIELD} value={reason} onChange={(e) => setReason(e.target.value)} placeholder="why" />
          </Field>
          {forceable ? (
            <Field label="Force reason" hint="skips the guards it names, kept in the history">
              <input className={FIELD} value={force} onChange={(e) => setForce(e.target.value)} placeholder="why it moves anyway" />
            </Field>
          ) : null}
        </div>

        <p id="dgwhy" className={cn("text-[12.5px]", unmet.length ? "text-muted-foreground" : force.trim() ? "text-warning" : "text-success")}>
          {why}
        </p>
        {d.error ? (
          <p role="alert" className="text-destructive text-[12.5px]">
            {d.error}
          </p>
        ) : null}

        <div className="flex justify-end gap-2">
          <button type="button" className={outlineButton} onClick={onClose}>
            Cancel
          </button>
          <button type="submit" className={primaryButton} disabled={!!unmet.length || d.busy}>
            {d.busy ? "Moving…" : `Move to ${stateName(d.to)}`}
          </button>
        </div>
      </form>
    </div>
  );
}

function Field({ label, hint, children }: { label: string; hint?: string; children: ReactNode }) {
  return (
    <label className="flex flex-col gap-1">
      <span className="text-[12px] font-medium">
        {label}
        {hint ? <span className="text-muted-foreground font-normal"> · {hint}</span> : null}
      </span>
      {children}
    </label>
  );
}
