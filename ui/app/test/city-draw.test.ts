// The City board's geometry in src/city-draw.ts. Written for ahto on 2026-12-12.
import assert from "node:assert/strict";
import { test } from "node:test";
import { depthOrder, project, turnXY } from "../src/city-draw.ts";

test("turnXY: four quarter turns come back, one turn maps the corners round the board", () => {
  assert.deepEqual(turnXY(10, 0, 2, 3), [2, 3]);
  assert.deepEqual(turnXY(10, 1, 2, 3), [7, 2]);
  assert.deepEqual(turnXY(10, 2, 2, 3), [8, 7]);
  assert.deepEqual(turnXY(10, 4, 2, 3), [2, 3]);
  assert.deepEqual(turnXY(10, 5, 2, 3), turnXY(10, 1, 2, 3));
});

test("project: flat is the turned point, isometric lifts by the height", () => {
  assert.deepEqual(project(10, 0, true, 2, 3, 9), [2, 3]);
  const [x0, y0] = project(10, 0, false, 2, 3);
  const [x1, y1] = project(10, 0, false, 2, 3, 4);
  assert.equal(x1, x0);
  assert.equal(y1, y0 - 4);
  assert.ok(Math.abs(x0 - (2 - 3) * Math.cos(Math.PI / 6)) < 1e-12);
});

test("depthOrder: farthest first for the turn, input untouched, same list on equal input", () => {
  const bs = [{ x: 5, y: 5 }, { x: 0, y: 0 }, { x: 9, y: 9 }, { x: 0, y: 9 }];
  const keep = JSON.stringify(bs);
  const o0 = depthOrder(bs, 10, 0);
  assert.deepEqual(o0[0], { x: 0, y: 0 });
  assert.deepEqual(o0[o0.length - 1], { x: 9, y: 9 });
  assert.equal(JSON.stringify(bs), keep);
  const o2 = depthOrder(bs, 10, 2);
  assert.deepEqual(o2[0], { x: 9, y: 9 });
  assert.deepEqual(o2[o2.length - 1], { x: 0, y: 0 });
  assert.deepEqual(depthOrder(bs, 10, 0), o0);
});
