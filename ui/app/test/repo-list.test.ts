// The Repositories board's search in src/lake-data.ts. Written for ahto on 2026-11-25 (PRD 0002 chunk 61).
import assert from "node:assert/strict";
import { test } from "node:test";
import { repoMatches } from "../src/lake-data.ts";

const repos = ["github.com/golang/go", "github.com/php/php-src", "github.com/nodejs/node", "gitlab.com/gitlab-org/gitlab", "/Users/me/work/ahto"];
const find = (q: string) => repos.filter((r) => repoMatches(r, q));

test("an empty or blank search matches every repository", () => {
  assert.deepEqual(find(""), repos);
  assert.deepEqual(find("   "), repos);
});

test("a search matches any part of the name, in any case", () => {
  assert.deepEqual(find("GOLANG"), ["github.com/golang/go"]);
  assert.deepEqual(find("gitlab.com"), ["gitlab.com/gitlab-org/gitlab"]);
  assert.deepEqual(find("ahto"), ["/Users/me/work/ahto"]);
});

test("every word must match, in any order", () => {
  assert.deepEqual(find("src php"), ["github.com/php/php-src"]);
  assert.deepEqual(find("node github"), ["github.com/nodejs/node"]);
  assert.deepEqual(find("node gitlab"), []);
});
