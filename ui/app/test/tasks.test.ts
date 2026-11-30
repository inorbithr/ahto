// The task board's pure helpers (src/tasks.ts): refusals and conflicts out of a failed SetState, the guards a
// move needs fields for, subtree rollups, columns, due tones, pull request labels and history lines. No network.
// Written for ahto on 2026-11-30 (atlas/prd/0002, the task board).
import assert from "node:assert/strict";
import { test } from "node:test";
import { ApiError } from "../src/api.ts";
import { closed, columns, conflictOf, dueTone, fieldGuards, opLine, prLabel, refusalOf, rollups, stateEnum, stateKey, type Task } from "../src/tasks.ts";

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
