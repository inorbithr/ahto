// The Arrow time-lapse: src/arrow-ipc.ts reading a real IPC stream and ArrowLapse assembling frames from it.
// The fixture is a real answer of the ahto gateway (StreamTimeLapse of the public solgo repository, folder abi,
// by month) in both forms, so the Arrow form must give exactly the frames the JSON form gives.
import { create, fromJson, type JsonValue } from "@bufbuild/protobuf";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { ArrowStreamReader, type ArrowBatch } from "../src/arrow-ipc.ts";
import { StreamTimeLapseResponseSchema, type StreamTimeLapseResponse } from "../src/gen/ahto/source/v1/source_pb.ts";
import { ArrowLapse, LapseBuffer } from "../src/playback.ts";

type Fixture = { arrow: ({ json: JsonValue } | { bytes: string })[]; json: JsonValue[] };
const fx: Fixture = JSON.parse(readFileSync(new URL("./fixtures/time-lapse-abi.json", import.meta.url), "utf8"));
const parse = (j: JsonValue) => fromJson(StreamTimeLapseResponseSchema, j);
const bytesOf = (b: string) => new Uint8Array(Buffer.from(b, "base64"));
const payloads = () => fx.arrow.flatMap((m) => ("bytes" in m ? [bytesOf(m.bytes)] : []));
const joined = () => Buffer.concat(payloads());
/** The last payload: the stream's end-of-stream marker (0xFFFFFFFF, then a zero length). */
const MARK = 8;
/** `b` cut into pieces of `n` bytes, as a socket may deliver it. */
const pieces = (b: Uint8Array, n: number) => Array.from({ length: Math.ceil(b.length / n) }, (_, i) => b.subarray(i * n, (i + 1) * n));

/** The frames the JSON form gives, read the way the page reads it. */
function fromJsonForm() {
  const buf = new LapseBuffer();
  for (const j of fx.json) buf.add(parse(j));
  return buf;
}

/** The frames the Arrow form gives, the binary payloads cut into pieces of `n` bytes (0: as sent). */
function fromArrowForm(n = 0, extra: StreamTimeLapseResponse[] = []) {
  const buf = new LapseBuffer();
  const a = new ArrowLapse(buf);
  let told = 0;
  const msgs = fx.arrow.map((m) => ("json" in m ? parse(m.json) : null));
  for (const [i, m] of fx.arrow.entries()) {
    if ("json" in m) {
      if (a.bucket(msgs[i]!)) told++;
      continue;
    }
    // Buckets heard after the fixture's last one: their message comes before the bytes, their rows never do.
    if (i === fx.arrow.findIndex((x) => "bytes" in x)) for (const e of extra) a.bucket(e);
    for (const p of n ? pieces(bytesOf(m.bytes), n) : [bytesOf(m.bytes)]) if (a.bytes(p)) told++;
  }
  if (a.end()) told++;
  return { buf, told };
}

const rowsOf = (batches: ArrowBatch[]) =>
  batches.flatMap((b) =>
    Array.from({ length: b.length }, (_, i) => [b.columns.bucket[i], b.columns.path[i], b.columns.status[i], b.columns.size[i], b.columns.lines[i], b.columns.language[i], b.columns.role[i]]),
  );

test("ArrowStreamReader reads the gateway's IPC stream: schema, dictionaries, rows and the end marker", () => {
  const r = new ArrowStreamReader();
  const all = joined();
  const batches = r.push(all.subarray(0, all.length - MARK));
  assert.equal(r.ended, false, "not ended before the end-of-stream marker");
  assert.deepEqual(r.push(all.subarray(all.length - MARK)), []);
  assert.deepEqual([...payloads().at(-1)!], [0xff, 0xff, 0xff, 0xff, 0, 0, 0, 0]);
  assert.equal(r.ended, true);
  assert.deepEqual(
    r.fields?.map((f) => [f.name, f.dictionary ? "dict" : f.type.kind]),
    [["bucket", "int"], ["path", "dict"], ["status", "dict"], ["size", "int"], ["lines", "int"], ["language", "dict"], ["role", "dict"]],
  );
  const rows = rowsOf(batches);
  const want = fx.json.flatMap((j) => {
    const m = parse(j);
    return m.changes.map((c) => [Number(m.frame), c.path, c.status, c.size === undefined ? null : Number(c.size), c.lines === undefined ? null : Number(c.lines), c.language || null, c.role || null]);
  });
  assert.equal(rows.length, 74);
  const key = (r: unknown[]) => JSON.stringify(r.map((v) => (v === "" ? null : v)));
  assert.deepEqual(rows.map(key).sort(), want.map(key).sort());
});

test("ArrowStreamReader gives the same rows however the bytes are cut, and refuses what it cannot read", () => {
  const whole = rowsOf(new ArrowStreamReader().push(joined()));
  for (const n of [1, 7, 4096]) {
    const r = new ArrowStreamReader();
    const got = pieces(joined(), n).flatMap((p) => r.push(p));
    assert.deepEqual(rowsOf(got), whole, `cut every ${n} bytes`);
    assert.equal(r.ended, true);
  }
  // A message whose metadata is not a FlatBuffer it knows.
  const junk = new Uint8Array([0xff, 0xff, 0xff, 0xff, 8, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0]);
  assert.throws(() => new ArrowStreamReader().push(junk));
});

test("ArrowLapse builds exactly the frames of the JSON form, whole or in 7-byte pieces", () => {
  const want = fromJsonForm();
  for (const n of [0, 7]) {
    const { buf, told } = fromArrowForm(n);
    assert.deepEqual(buf.frames, want.frames, `pieces of ${n || "as sent"}`);
    assert.equal(buf.total, 4);
    assert.equal(buf.done, true);
    assert.ok(told >= 1);
  }
  assert.deepEqual(
    want.frames.map((f) => f.changes.length),
    [24, 23, 7, 20],
  );
});

test("ArrowLapse holds a bucket past the batch's last until its rows or the end: a bucket without rows is empty", () => {
  const later = create(StreamTimeLapseResponseSchema, { frame: 5n, frames: 5n, frameEnd: true, commit: "c5", commits: 1n, authors: 1n });
  const { buf } = fromArrowForm(0, [later]);
  assert.equal(buf.frames.length, 5);
  assert.deepEqual(buf.frames.slice(0, 4), fromJsonForm().frames);
  assert.deepEqual(buf.frames[4], { index: 4, start: 0, commit: "c5", commits: 1, authors: 1, changes: [] });
  assert.equal(buf.total, 5);
});

test("ArrowLapse passes the JSON form through, for a gateway that does not know the format", () => {
  const buf = new LapseBuffer();
  const a = new ArrowLapse(buf);
  for (const j of fx.json) a.bucket(parse(j));
  a.end();
  assert.deepEqual(buf.frames, fromJsonForm().frames);
  assert.equal(buf.done, true);
});

test("ArrowLapse fails rather than show a wrong frame: rows before their bucket, or a stream cut short", () => {
  // Rows with no bucket message before them.
  assert.throws(() => new ArrowLapse(new LapseBuffer()).bytes(joined()), /rows for bucket 1 before that bucket/);
  // The bytes stop before the end-of-stream marker.
  const a = new ArrowLapse(new LapseBuffer());
  for (const m of fx.arrow) if ("json" in m) a.bucket(parse(m.json));
  const all = joined();
  a.bytes(all.subarray(0, all.length - MARK));
  assert.throws(() => a.end(), /ended before its end-of-stream marker/);
});
