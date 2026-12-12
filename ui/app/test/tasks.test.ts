// The task board's pure helpers (src/tasks.ts): refusals and conflicts out of a failed SetState, the guards a
// move needs fields for, subtree rollups, columns, due tones, pull request labels and history lines. No network.
// Written for ahto on 2026-11-30 (atlas/prd/0002, the task board).
import assert from "node:assert/strict";
import { test } from "node:test";
import { ApiError } from "../src/api.ts";
import { closed, columns, defaultScope, emptyText, parseScope, rememberScope, storedScope, conflictOf, dueTone, fieldGuards, missText, moveSettled, moveTask, opLine, planNote, planTasks, prLabel, refusalOf, reordered, reorderArgs, rollups, siblingBeside, stateEnum, stateKey, type Task } from "../src/tasks.ts";

const task = (o: Partial<Task>): Task => ({
  id: "", parent_id: "", rank: "", title: "", body: "", state: "STATE_BACKLOG", size: "", hours: 0, start_on: "", due_on: "",
  labels: [], assignee: "", repository_id: "", acceptance: [], evidence: [], pr: "", deleted: false, version: "1",
  created_at: "", created_by: "", updated_at: "", ...o,
});

test("state names go both ways", () => {
  assert.equal(stateKey("STATE_DOING"), "doing");
  assert.equal(stateKey(""), "backlog");
  assert.equal(stateEnum("review"), "STATE_REVIEW");
  assert.ok(closed("STATE_DROPPED") && closed("STATE_DONE") && !closed("STATE_READY"));
});

test("a refusal and a conflict come out of the error's details, in either JSON spelling", () => {
  const refused = new ApiError("refused", 400, "failed_precondition", undefined, [
    { "@type": "type.googleapis.com/ahto.task.v1.Refusal", guard: "dependencies_done", message: "waits on A", forceable: true, taskIds: ["A"] },
  ]);
  assert.deepEqual(refusalOf(refused), { guard: "dependencies_done", message: "waits on A", forceable: true, taskIds: ["A"] });
  const snake = new ApiError("refused", 400, "failed_precondition", undefined, [
    { "@type": "type.googleapis.com/ahto.task.v1.Refusal", guard: "open_children", message: "", forceable: false, task_ids: ["B", "C"] },
  ]);
  assert.deepEqual(refusalOf(snake)?.taskIds, ["B", "C"]);
  assert.equal(refusalOf(snake)?.forceable, false);
  assert.equal(refusalOf(new Error("plain")), null);
  assert.equal(conflictOf(refused), null);
  const lost = new ApiError("aborted", 409, "aborted", undefined, [{ "@type": "type.googleapis.com/ahto.task.v1.Conflict", current: { version: "7" } }]);
  assert.equal(conflictOf(lost), "7");
});

test("field guards: evidence for done, a reason to drop or to leave done", () => {
  assert.deepEqual(fieldGuards(task({}), "done"), ["evidence"]);
  assert.deepEqual(fieldGuards(task({ pr: "#3" }), "done"), []);
  assert.deepEqual(fieldGuards(task({ evidence: ["tests pass"] }), "done"), []);
  assert.deepEqual(fieldGuards(task({}), "dropped"), ["reason"]);
  assert.deepEqual(fieldGuards(task({ state: "STATE_DONE" }), "review"), ["reason"]);
  assert.deepEqual(fieldGuards(task({}), "doing"), []);
});

test("rollups count the whole subtree, and dropped hours do not count", () => {
  const tasks = [
    task({ id: "r" }),
    task({ id: "a", parent_id: "r", state: "STATE_DONE", hours: 2, due_on: "2026-12-01" }),
    task({ id: "b", parent_id: "r", state: "STATE_DROPPED", hours: 5 }),
    task({ id: "c", parent_id: "a", state: "STATE_DOING", hours: 3, due_on: "2026-12-09" }),
  ];
  const r = rollups(tasks).get("r")!;
  assert.deepEqual(r, { total: 3, closed: 2, done: 1, dropped: 1, hours: 5, due: "2026-12-09" });
  assert.equal(rollups(tasks).get("c")!.total, 0);
});

test("columns keep the six states in order with their open hours", () => {
  const cols = columns([task({ id: "x", state: "STATE_READY", hours: 2 }), task({ id: "y", state: "STATE_READY", hours: 1.5 })]);
  assert.deepEqual(cols.map((c) => c.k), ["backlog", "ready", "doing", "review", "done", "dropped"]);
  assert.equal(cols[1].cards.length, 2);
  assert.equal(cols[1].hours, 3.5);
});

test("due tones and pull request labels", () => {
  const now = new Date(2026, 10, 30);
  assert.equal(dueTone("2026-11-29", "STATE_DOING", now), "overdue");
  assert.equal(dueTone("2026-11-30", "STATE_DOING", now), "today");
  assert.equal(dueTone("2026-11-29", "STATE_DONE", now), "");
  assert.equal(dueTone("", "STATE_DOING", now), "");
  assert.equal(prLabel("https://github.com/o/r/pull/142"), "#142");
  assert.equal(prLabel("142"), "#142");
  assert.equal(prLabel("#9"), "#9");
  assert.equal(prLabel("feature-branch"), "feature-branch");
});

test("history lines read as plain words", () => {
  assert.equal(opLine({ kind: "OP_KIND_CREATE", body: '{"title":"Board page"}' }), "Created as “Board page”");
  assert.equal(opLine({ kind: "OP_KIND_STATE", body: '{"state":"STATE_DONE","pr":"https://x/pull/7"}' }), "Moved to Done, with #7");
  assert.equal(opLine({ kind: "OP_KIND_STATE", body: '{"state":"STATE_DROPPED","reason":"not needed"}' }), "Moved to Dropped, because not needed");
  assert.equal(opLine({ kind: "OP_KIND_SET", body: '{"due_on":"x","hours":2}' }), "Changed due, hours");
  assert.equal(opLine({ kind: "OP_KIND_LINK", body: '{"kind":"LINK_KIND_DEPENDS_ON","to_id":"A"}' }, () => "Board page"), "Needs Board page");
  assert.equal(opLine({ kind: "OP_KIND_DELETE", body: "not json" }), "Removed");
});

const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { "content-type": "application/json" } });

test("the plan view reads every page of days and the misses of the first page", async () => {
  const asked: string[] = [];
  const real = globalThis.fetch;
  globalThis.fetch = (async (input: string | URL | Request) => {
    const url = String(input);
    asked.push(url);
    const second = new URL(url, "http://x").searchParams.get("page_token") === "p2";
    return json(
      second
        ? { days: [{ day: "2026-12-02", hours: 2, items: [{ task_id: "b", title: "B", hours: 2, ends: true }] }], planned: 2, ends_on: "2026-12-02" }
        : {
            days: [{ day: "2026-12-01", hours: 8, items: [{ task_id: "a", title: "A", hours: 8, ends: false, due_on: "2026-12-03" }] }],
            misses: [{ task: { id: "m", title: "M" }, reason: "after_due", ends_on: "2026-12-09", due_on: "2026-12-05" }],
            planned: 2,
            unestimated: 1,
            ends_on: "2026-12-02",
            next_page_token: "p2",
          },
    );
  }) as typeof fetch;
  try {
    const plan = await planTasks("root");
    assert.deepEqual(plan.days.map((d) => d.day), ["2026-12-01", "2026-12-02"]);
    assert.equal(plan.misses.length, 1);
    assert.equal(plan.planned, 2);
    assert.match(asked[0], /\/v1\/tasks\/plan\?root_id=root&page_size=1000$/);
    assert.match(asked[1], /page_token=p2/);
  } finally {
    globalThis.fetch = real;
  }
  assert.equal(missText({ reason: "after_due", ends_on: "2026-12-09" }), "Ends after its due day, planned to end 2026-12-09");
  assert.equal(missText({ reason: "dependency_cycle", ends_on: "" }), "Waits in a loop of dependencies");
});

test("order inside a column: a drop or a nudge places a card next to a sibling", async () => {
  const col = [
    { id: "a", parent_id: "p" },
    { id: "x", parent_id: "q" },
    { id: "b", parent_id: "p" },
    { id: "c", parent_id: "p" },
  ];
  assert.deepEqual(reorderArgs(col, "a", "c"), { parent_id: "p", after_id: "c" });
  assert.deepEqual(reorderArgs(col, "c", "a"), { parent_id: "p", before_id: "a" });
  assert.equal(reorderArgs(col, "a", "x"), null); // another parent: a rank orders siblings only
  assert.equal(reorderArgs(col, "a", "a"), null);
  assert.equal(siblingBeside(col, "a", 1), "b"); // x is skipped
  assert.equal(siblingBeside(col, "c", 1), "");
  assert.equal(siblingBeside(col, "b", -1), "a");
  assert.deepEqual(reordered(col, "a", { after_id: "c" }).map((c) => c.id), ["x", "b", "c", "a"]);
  assert.deepEqual(reordered(col, "c", { before_id: "b" }).map((c) => c.id), ["a", "x", "c", "b"]);

  let sent: { url: string; body: string } | undefined;
  const real = globalThis.fetch;
  globalThis.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
    sent = { url: String(input), body: String(init?.body) };
    return json({ task: { id: "a" } });
  }) as typeof fetch;
  try {
    await moveTask("a", { expected_version: "3", parent_id: "p", after_id: "c" });
  } finally {
    globalThis.fetch = real;
  }
  assert.match(sent!.url, /\/v1\/tasks\/a\/move$/);
  assert.deepEqual(JSON.parse(sent!.body), { expected_version: "3", parent_id: "p", after_id: "c" });
});

test("the plan stops on an empty page and says when the page cap cut it short", async () => {
  const real = globalThis.fetch;
  let calls = 0;
  try {
    globalThis.fetch = (async () => {
      calls++;
      return json({ days: [], planned: 0, next_page_token: "more" });
    }) as typeof fetch;
    const empty = await planTasks("r");
    assert.equal(calls, 1); // an empty page with a token would never end
    assert.notEqual(empty.truncated, true);

    calls = 0;
    globalThis.fetch = (async () => {
      calls++;
      return json({ days: [{ day: `2026-12-0${calls}`, hours: 1, items: [] }], next_page_token: "more" });
    }) as typeof fetch;
    const capped = await planTasks("r", 3);
    assert.equal(calls, 3);
    assert.equal(capped.days.length, 3);
    assert.equal(capped.truncated, true);
  } finally {
    globalThis.fetch = real;
  }
});

test("a refused move gives the notice, a lost race is retried once, and a failed plan says so", async () => {
  const real = globalThis.fetch;
  const bodies: string[] = [];
  const t = { id: "a", title: "Alpha", version: "1" };
  const fail = (status: number, code: string, details: unknown[]) => new Response(JSON.stringify({ code, message: code, details }), { status, headers: { "content-type": "application/json" } });
  try {
    globalThis.fetch = (async (_u: unknown, init?: RequestInit) => {
      bodies.push(String(init?.body));
      return bodies.length === 1 ? fail(409, "aborted", [{ "@type": "type.googleapis.com/ahto.task.v1.Conflict", current: { version: "7" } }]) : json({ task: { id: "a" } });
    }) as typeof fetch;
    assert.equal(await moveSettled(t, { parent_id: "p", after_id: "c" }), "");
    assert.equal(bodies.length, 2);
    assert.equal(JSON.parse(bodies[1]).expected_version, "7"); // the retry uses the server's version

    bodies.length = 0;
    globalThis.fetch = (async (_u: unknown, init?: RequestInit) => {
      bodies.push(String(init?.body));
      return fail(409, "aborted", [{ "@type": "type.googleapis.com/ahto.task.v1.Conflict", current: { version: "7" } }]);
    }) as typeof fetch;
    assert.match(await moveSettled(t, { parent_id: "p", after_id: "c" }), /^Alpha was not moved: /);
    assert.equal(bodies.length, 2); // retried once, then gave up

    globalThis.fetch = (async () => fail(400, "failed_precondition", [])) as typeof fetch;
    assert.match(await moveSettled(t, { parent_id: "p", before_id: "c" }), /^Alpha was not moved: /);
  } finally {
    globalThis.fetch = real;
  }
  assert.equal(planNote(null, "boom"), "The plan did not load: boom");
  assert.equal(planNote(null, ""), "Planning the open tasks…");
  assert.equal(planNote({ days: [], misses: [], planned: 0, unestimated: 0, ends_on: "" }, ""), "");
});

test("the board opens on the whole subtree when the level below has few cards with tasks inside", () => {
  const root = task({ id: "r", parent_id: "" });
  const kids = (n: number) => Array.from({ length: n }, (_, i) => task({ id: `c${i}`, parent_id: "r" }));
  assert.equal(defaultScope([root, ...kids(22)], ""), "tree", "one root with 22 inside");
  assert.equal(defaultScope([root], ""), "children", "a lone task has nothing inside");
  assert.equal(defaultScope([root, ...kids(2)], "r"), "children", "a level of leaves");
  const wide = ["a", "b", "c", "d"].map((id) => task({ id, parent_id: "" }));
  assert.equal(defaultScope([...wide, task({ id: "x", parent_id: "a" })], ""), "children", "four roots is a board already");
  assert.equal(defaultScope([], ""), "children");
});

test("an empty column says how many tasks sit one level down, and inside which card", () => {
  const all = [task({ id: "r", title: "Supervisor" }), ...Array.from({ length: 12 }, (_, i) => task({ id: `d${i}`, parent_id: "r", state: "STATE_DONE" }))];
  assert.deepEqual(emptyText(all, "", "done"), { text: "12 done inside Supervisor", deeper: true });
  assert.deepEqual(emptyText(all, "", "doing"), { text: "Nothing here", deeper: false });
  assert.deepEqual(emptyText(all, "r", "done"), { text: "Nothing here", deeper: false }, "at their own level they are cards");
  const deep = [...all, task({ id: "g", parent_id: "d0", state: "STATE_DROPPED" })];
  assert.equal(emptyText(deep, "", "dropped").text, "1 dropped inside Supervisor", "a grandchild counts under the card of the level");
  const two = [...deep, task({ id: "s", title: "Other" }), task({ id: "e", parent_id: "s", state: "STATE_DONE" })];
  assert.equal(emptyText(two, "", "done").text, "13 done below", "several cards: no single name");
  assert.deepEqual(emptyText([], "", "done"), { text: "Nothing here", deeper: false });
});

test("the Children or Whole subtree choice is kept per browser and a bad value is ignored", () => {
  const mem = new Map<string, string>();
  const st = { getItem: (k: string) => mem.get(k) ?? null, setItem: (k: string, v: string) => void mem.set(k, v), removeItem: (k: string) => void mem.delete(k) };
  assert.equal(storedScope(st), null);
  rememberScope("tree", st);
  assert.equal(storedScope(st), "tree");
  rememberScope("children", st);
  assert.equal(storedScope(st), "children");
  mem.set("ahto.tasks.scope", "sideways");
  assert.equal(storedScope(st), null);
  assert.equal(storedScope(null), null);
  assert.doesNotThrow(() => rememberScope("tree", null));
  assert.equal(parseScope("tree"), "tree");
  assert.equal(parseScope(null), null);
  assert.equal(storedScope({ ...st, getItem: () => { throw new Error("blocked"); } }), null);
});
