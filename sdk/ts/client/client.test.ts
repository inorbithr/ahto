// Tests of the idempotency transport against an in-memory gateway stub (Connect's router
// transport). Run with `mise run sdk:ts:test`. The stub keeps no record of its own: what it
// sees is the headers of each call, and it fails the way a dropped connection does when told to.

import assert from "node:assert/strict";
import { test } from "node:test";
import { Code, ConnectError, createClient, createRouterTransport } from "@connectrpc/connect";
import type { ConnectRouter } from "@connectrpc/connect";
import { BaseService } from "../src/ahto/base/v1/base_pb.ts";
import { TaskService } from "../src/ahto/task/v1/task_pb.ts";
import { idempotent, newCall, outcomeKey, outcomeUnknownText, validKey } from "./index.ts";
import { keyedMethods } from "./keyed.gen.ts";

interface Stub {
  /** Keys seen per method, "" for a call without one. */
  seen: Map<string, string[]>;
  infoCalls: number;
  /** How the next calls of addTask end: "drop" is an Unavailable with no detail, "retry" one with RetryInfo. */
  failAdd: ("drop" | "retry" | "ok")[];
  keeps: boolean | "absent" | "unimplemented";
  replayKey?: string;
}

function gateway(s: Stub) {
  const note = (method: string, h: Headers) => {
    const l = s.seen.get(method) ?? [];
    l.push(h.get("Idempotency-Key") ?? "");
    s.seen.set(method, l);
  };
  return createRouterTransport((r: ConnectRouter) => {
    r.service(BaseService, {
      getInfo() {
        s.infoCalls++;
        if (s.keeps === "unimplemented") throw new ConnectError("no such call", Code.Unimplemented);
        // An old gateway leaves the field out: protobuf's default is false.
        return s.keeps === "absent" ? {} : { keepsRequestRecord: s.keeps };
      },
    });
    r.service(TaskService, {
      addTask(_req, ctx) {
        note("add", ctx.requestHeader);
        const how = s.failAdd.shift() ?? "ok";
        if (how === "drop") throw new ConnectError("connection reset", Code.Unavailable);
        if (how === "retry") {
          // The gateway's own "still reading, ask again": a RetryInfo detail (google.rpc.RetryInfo, field 1 = a Duration).
          const e = new ConnectError("still reading", Code.Unavailable);
          // A client reads a detail off the wire as {type, value}.
          e.details.push({ type: "google.rpc.RetryInfo", value: new Uint8Array([0x0a, 0x02, 0x08, 0x01]) });
          throw e;
        }
        if (s.replayKey !== undefined && ctx.requestHeader.get("Idempotency-Key") === s.replayKey) {
          ctx.responseHeader.set("Idempotency-Replayed", "true");
        }
        return {};
      },
      getTask(_req, ctx) {
        note("get", ctx.requestHeader);
        return {};
      },
    });
  });
}

function setup(partial: Partial<Stub> = {}) {
  const s: Stub = { seen: new Map(), infoCalls: 0, failAdd: [], keeps: true, ...partial };
  const pauses: number[] = [];
  const transport = idempotent(gateway(s), {
    sleep: async (ms) => void pauses.push(ms),
    random: () => 1,
  });
  return { s, pauses, tasks: createClient(TaskService, transport) };
}

test("every write carries a key, a read carries none", async () => {
  const { s, tasks } = setup();
  await tasks.addTask({});
  await tasks.addTask({});
  await tasks.getTask({});
  const adds = s.seen.get("add") ?? [];
  assert.equal(adds.length, 2);
  for (const k of adds) assert.match(k, /^[0-9a-f]{32}$/);
  assert.notEqual(adds[0], adds[1]);
  assert.deepEqual(s.seen.get("get"), [""]);
  assert.equal(s.infoCalls, 1, "GetInfo is asked once, then kept");
});

test("the keyed table is the gateway's rule: writes are in it, reads and sign-in are not", () => {
  assert.ok(keyedMethods.has("/ahto.task.v1.TaskService/AddTask"));
  assert.ok(!keyedMethods.has("/ahto.task.v1.TaskService/ListTasks"));
  assert.ok(!keyedMethods.has("/ahto.task.v1.TaskService/GetTask"));
  assert.ok(![...keyedMethods].some((m) => m.includes("IdentityService")));
});

test("a dropped connection is retried with the same key when the gateway keeps its record", async () => {
  const { s, pauses, tasks } = setup({ failAdd: ["drop", "drop", "ok"], replayKey: undefined });
  await tasks.addTask({});
  const adds = s.seen.get("add") ?? [];
  assert.equal(adds.length, 3);
  assert.equal(new Set(adds).size, 1, "the same key on every try");
  assert.deepEqual(pauses, [250, 500], "jitter at its top (random = 1) gives the full pauses");
});

test("the pause is cut by a random share of up to half", async () => {
  const s: Stub = { seen: new Map(), infoCalls: 0, failAdd: ["drop", "drop", "ok"], keeps: true };
  const pauses: number[] = [];
  const tasks = createClient(TaskService, idempotent(gateway(s), { sleep: async (ms) => void pauses.push(ms), random: () => 0 }));
  await tasks.addTask({});
  assert.deepEqual(pauses, [125, 250]);
});

test("three drops end Unavailable, may or may not have been applied, with the key", async () => {
  const { s, tasks } = setup({ failAdd: ["drop", "drop", "drop"] });
  const err = await tasks.addTask({}).then(() => undefined, (e: unknown) => ConnectError.from(e));
  assert.equal(err?.code, Code.Unavailable);
  assert.match(err?.rawMessage ?? "", new RegExp(outcomeUnknownText));
  const sent = s.seen.get("add") ?? [];
  assert.equal(sent.length, 3);
  assert.equal(outcomeKey(err), sent[0]);
});

test("against an old gateway (no field) a drop is not retried and may or may not have been applied", async () => {
  for (const keeps of ["absent", false, "unimplemented"] as const) {
    const { s, pauses, tasks } = setup({ keeps, failAdd: ["drop", "ok"] });
    const err = await tasks.addTask({}).then(() => undefined, (e: unknown) => ConnectError.from(e));
    assert.equal(err?.code, Code.Unavailable, String(keeps));
    assert.match(err?.rawMessage ?? "", /may or may not have been applied/);
    assert.equal((s.seen.get("add") ?? []).length, 1, `${keeps}: one try only`);
    assert.deepEqual(pauses, []);
    assert.equal(outcomeKey(err), (s.seen.get("add") ?? [])[0]);
  }
});

test("a RetryInfo refusal is retried even against an old gateway, and keeps its own error if it never lifts", async () => {
  const old = setup({ keeps: "absent", failAdd: ["retry", "ok"] });
  await old.tasks.addTask({});
  const sent = old.s.seen.get("add") ?? [];
  assert.equal(sent.length, 2);
  assert.equal(sent[0], sent[1]);

  const stuck = setup({ keeps: "absent", failAdd: ["retry", "retry", "retry"] });
  const err = await stuck.tasks.addTask({}).then(() => undefined, (e: unknown) => ConnectError.from(e));
  assert.equal(err?.code, Code.Unavailable);
  assert.equal(err?.rawMessage, "still reading");
  assert.equal(outcomeKey(err), undefined, "the gateway said it did not take the call");
});

test("a call with its own key sends it first, then derived keys; replayed reads the mark", async () => {
  const { s, tasks } = setup();
  const call = newCall("order-4711");
  await tasks.addTask({}, { contextValues: call.values });
  s.replayKey = "order-4711";
  await tasks.addTask({}, { contextValues: call.values });
  const adds = s.seen.get("add") ?? [];
  assert.equal(adds[0], "order-4711");
  assert.match(adds[1], /^[0-9a-f]{64}$/);
  assert.equal(call.replayed(), false);
  s.replayKey = adds[0];
  const again = newCall("order-4711");
  await tasks.addTask({}, { contextValues: again.values });
  assert.equal(again.replayed(), true);
});

test("a key the gateway would refuse is refused before any call", () => {
  assert.throws(() => newCall("x".repeat(256)), /printable ASCII/);
  assert.throws(() => newCall("tab\there"), /printable ASCII/);
  assert.ok(validKey("a b"));
});
