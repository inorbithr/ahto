// The Repositories board's rows (src/lake-data.ts) and its pager (src/paging.ts): one ListRepositories
// page with stats becomes the board's lines. Written for ahto on 2026-11-25 (PRD 0002, ADR 0004).
import assert from "node:assert/strict";
import { test } from "node:test";
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { RepositorySchema, RepositoryStatsSchema } from "../src/gen/ahto/source/v1/source_pb.ts";
import { repoLineOf, troubleOf } from "../src/lake-data.ts";
import { addPage } from "../src/paging.ts";

const repo = (stats?: Parameters<typeof create<typeof RepositoryStatsSchema>>[1]) =>
  create(RepositorySchema, {
    name: "github.com/golang/go",
    defaultBranch: "master",
    ...(stats ? { stats: create(RepositoryStatsSchema, stats) } : {}),
  });

test("a repository with stats becomes a full line", () => {
  const at = Date.UTC(2026, 10, 20);
  const r = repoLineOf(
    repo({
      headCommit: "abc123",
      monthlyCommits: [1n, 0n, 4n],
      firstMonth: "2023-12",
      changes: 66000n,
      people: 2900n,
      topPeople: ["Russ Cox", "Robert Griesemer"],
      files: 15000n,
      bytes: 380000000n,
      lastChangeTime: timestampFromMs(at),
      lastChangeAuthor: "Ian Lance Taylor",
    }),
  );
  assert.equal(r.repo, "github.com/golang/go");
  assert.equal(r.branch, "master");
  assert.equal(r.commit, "abc123");
  assert.deepEqual(r.monthly, [1, 0, 4]);
  assert.equal(r.changes, 66000);
  assert.equal(r.people, 2900);
  assert.deepEqual(r.topPeople, ["Russ Cox", "Robert Griesemer"]);
  assert.equal(r.files, 15000);
  assert.equal(r.bytes, 380000000);
  assert.deepEqual(r.last, { time: at, author: "Ian Lance Taylor" });
  assert.equal(r.error, undefined);
  assert.equal(troubleOf(r), null);
});

test("a repository without stats is from an older ahto", () => {
  const r = repoLineOf(repo());
  assert.equal(r.outdated, true);
  assert.equal(r.changes, 0);
  assert.equal(troubleOf(r)?.title, "Needs a newer ahto");
});

test("a repository with no snapshot yet is not read yet, and says why", () => {
  const waiting = repoLineOf(repo({}));
  assert.equal(waiting.unread, true);
  assert.equal(troubleOf(waiting)?.title, "Not read yet");
  assert.match(troubleOf(waiting)!.text, /has not finished/);

  const failed = repoLineOf(repo({ lastError: "clone: repository not found" }));
  assert.equal(failed.unread, true);
  assert.equal(failed.syncError, "clone: repository not found");
  assert.equal(troubleOf(failed)?.text, "Its first sync failed: clone: repository not found");
});

test("a failed sync over a good snapshot keeps the numbers and the error", () => {
  const r = repoLineOf(repo({ headCommit: "abc123", changes: 5n, lastError: "fetch: timeout" }));
  assert.equal(r.unread, undefined);
  assert.equal(r.error, undefined);
  assert.equal(r.changes, 5);
  assert.equal(r.syncError, "fetch: timeout");
});

test("the next page adds only the repositories not shown yet", () => {
  const name = (r: { name: string }) => r.name;
  const first = [{ name: "a" }, { name: "b" }];
  // A repository added between two pages moves the rest down by one: "b" comes again.
  const got = addPage(first, { rows: [{ name: "b" }, { name: "c" }], next: "" }, name);
  assert.deepEqual(got.rows.map(name), ["a", "b", "c"]);
  assert.equal(got.next, "");
});
