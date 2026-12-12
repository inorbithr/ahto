// ListAuthors is read from the JSON as the gateway sent it, with no schema copy (study 0073, PR 7). The people it
// gives are the people `parse` and the old `peopleFrom` gave: int64 as a string, timestamps with a fraction or an
// offset, an unset field, a profile or none, a field this UI does not know.
import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import { fromJson } from "@bufbuild/protobuf";
import { TimestampSchema, timestampMs } from "@bufbuild/protobuf/wkt";
import { clearSourceCache, listAuthors } from "../src/source.ts";
import { jsonTimestampMs, parse } from "../src/api.ts";
import { peopleFrom } from "../src/lake-data.ts";
import { plausibleMs } from "../src/format.ts";
import { ListAuthorsResponseSchema } from "../src/gen/ahto/source/v1/source_pb.ts";

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
  clearSourceCache();
});

const tricky = {
  authors: [
    { name: "Ann Lée", email: "ann@x.org", commits: "9007199254740993", firstTime: "2015-01-02T03:04:05Z", lastTime: "2024-05-06T07:08:09.123456789Z", profile: { forge: "github", login: "ann", url: "https://github.com/ann" }, nameSource: "NAME_SOURCE_MAILMAP" },
    { name: "bot", commits: "3", firstTime: "2020-02-29T23:59:59.9996Z", lastTime: "2021-01-01T00:00:00+01:30", profile: { forge: "github", login: "dependabot[bot]", url: "u", bot: true } },
    { email: "only@x.org", commits: 0, lastTime: "1969-12-31T23:59:59.999Z", profile: { unlinked: true }, futureField: [1, { a: 2 }] },
    {},
  ],
  total: "4",
  alsoNew: true,
};

/** What the page did before: the message `parse` makes, read as the old `peopleFrom` read it. */
const oracle = (json: unknown) =>
  parse(ListAuthorsResponseSchema, json as never).authors.map((o) => ({
    name: o.name,
    email: o.email,
    commits: Number(o.commits),
    first: o.firstTime ? plausibleMs(timestampMs(o.firstTime)) : undefined,
    last: o.lastTime ? plausibleMs(timestampMs(o.lastTime)) : undefined,
    profile: o.profile?.login ? { forge: o.profile.forge, login: o.profile.login, url: o.profile.url, bot: o.profile.bot } : undefined,
  }));

test("people read from the JSON are the people the schema copy gave", () => {
  assert.deepEqual(peopleFrom(tricky), oracle(tricky));
  assert.deepEqual(peopleFrom({}), []);
});

test("a timestamp reads as the message's timestampMs does", () => {
  for (const t of ["1970-01-01T00:00:00Z", "2015-01-02T03:04:05.1Z", "2024-05-06T07:08:09.123456789Z", "2020-02-29T23:59:59.9996Z", "2021-01-01T00:00:00-05:00", "0001-01-01T00:00:00Z", "9999-12-31T23:59:59.999999999Z"]) {
    assert.equal(jsonTimestampMs(t), timestampMs(fromJson(TimestampSchema, t)), t);
  }
  for (const bad of ["", "2024-05-06", "2024-05-06 07:08:09Z", "2024-13-06T07:08:09Z", "10000-01-01T00:00:00Z"]) {
    assert.throws(() => jsonTimestampMs(bad), Error, bad);
    assert.throws(() => fromJson(TimestampSchema, bad), Error, bad);
  }
});

test("listAuthors keeps the answer as sent, no message is made, and asks once", async () => {
  let asked = 0;
  globalThis.fetch = (async () => {
    asked++;
    return new Response(JSON.stringify(tricky), { status: 200 });
  }) as typeof fetch;
  const a = await listAuthors("r", "c".repeat(40));
  const b = await listAuthors("r", "c".repeat(40));
  assert.equal(asked, 1);
  assert.equal(a, b);
  assert.equal("$typeName" in a, false);
  assert.equal("$typeName" in a.authors![0], false);
  assert.deepEqual(peopleFrom(a), oracle(tricky));
  assert.equal(Number(a.total), 4);
});
