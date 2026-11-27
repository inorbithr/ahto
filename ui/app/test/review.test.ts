// src/review.ts, on golang/go fcca25d's Gerrit change 867623 as the demo served it on 2026-11-27.
import assert from "node:assert/strict";
import { test } from "node:test";
import { commentThreads, readMessage, reviewerRows, reviewName, UNNAMED, verdictOf } from "../src/review.ts";

test("one row per person, each label at its latest vote; a masked name is unnamed", () => {
  const rows = reviewerRows([
    { name: "Gopher Robot", verdict: "Auto-Submit+1" },
    { name: "Dmitri Shuralyov", verdict: "Code-Review+1" },
    { name: "Dmitri Shuralyov", verdict: "Code-Review+2" },
    { name: "Hongxiang Jiang", verdict: "Code-Review+2" },
    { name: "[email hidden]", verdict: "LUCI-TryBot-Result+1" },
  ]);
  assert.deepEqual(
    rows.map((r) => [r.name, r.verdicts.map((v) => `${v.text}:${v.tone}`).join(",")]),
    [
      ["Gopher Robot", "Auto-Submit +1:good"],
      ["Dmitri Shuralyov", "Code-Review +2:good"],
      ["Hongxiang Jiang", "Code-Review +2:good"],
      [UNNAMED, "LUCI-TryBot-Result +1:good"],
    ],
  );
});

test("verdicts: GitHub's states and Gerrit's votes; anything else is not a verdict", () => {
  assert.deepEqual(verdictOf("changes_requested"), { label: "review", text: "Changes requested", tone: "bad" });
  assert.equal(verdictOf("Verified-1")?.tone, "bad");
  assert.equal(verdictOf("-Commit-Queue")?.text, "Commit-Queue removed");
  assert.equal(verdictOf("Published"), null);
});

test("a Gerrit message: its patch set and votes split off, bot data and account placeholders gone", () => {
  const vote = readMessage({ author: "Dmitri Shuralyov", body: "Patch Set 2: Code-Review+2" });
  assert.deepEqual([vote.patchSet, vote.votes.map((v) => v.text), vote.body, vote.event], [2, ["Code-Review +2"], "", true]);

  const bot = readMessage({ author: "[email hidden]", body: 'Patch Set 2:\n\nDry run: CV is trying the patch.\n\nBot data: {"action":"start"}' });
  assert.deepEqual([bot.author, bot.body, bot.event], [UNNAMED, "Dry run: CV is trying the patch.", false]);

  const on = readMessage({ author: "Gopher Robot", body: "Patch Set 2: -Commit-Queue\n\n(Performed by <GERRIT_ACCOUNT_60063> on behalf of <GERRIT_ACCOUNT_5976>)" });
  assert.equal(on.body, "(Performed by an account on behalf of an account)");
  assert.equal(on.votes[0].text, "Commit-Queue removed");

  const edit = readMessage({ author: "Gopher Robot", body: "Patch Set 2: Published edit on patch set 1." });
  assert.deepEqual([edit.patchSet, edit.votes.length, edit.body, edit.event], [2, 0, "Published edit on patch set 1.", true]);

  const pr = readMessage({ author: "ana", body: "Looks good, mail me at ana@example.com" });
  assert.deepEqual([pr.patchSet, pr.body, pr.event], [null, "Looks good, mail me at (email hidden)", false]);
});

test("inline comments: grouped by file, side and line, files and lines in order", () => {
  const t = commentThreads([
    { path: "b.go", line: 3, side: "new", body: "x" },
    { path: "a.go", line: 9, side: "new", body: "y" },
    { path: "b.go", line: 3, side: "new", body: "z" },
  ]);
  assert.deepEqual(
    t.map((x) => `${x.path}:${x.line}:${x.comments.length}`),
    ["a.go:9:1", "b.go:3:2"],
  );
  assert.equal(reviewName({ kind: "gerrit_change", number: 867623n }), "Gerrit change 867623");
  assert.equal(reviewName({ kind: "github_pr", number: 22n }), "Pull request #22");
});
