// src/commit-message.ts and the loose lists of src/markdown-render.ts, for the commit page (2026-11-24).
import assert from "node:assert/strict";
import { test } from "node:test";
import { EMAIL_HIDDEN, parseCommitMessage, pullRequestUrl } from "../src/commit-message.ts";
import { renderMarkdown } from "../src/markdown-render.ts";

test("a squash merge: the pull request from the subject, its commits as a list, the co-authors by name", () => {
  const m = parseCommitMessage(
    "State Verkle Tree (#39)\n\n* Eth blocks rpc\n\n* Some improvements...\n  wrapped on\n\n* Done\n\n---------\n\nCo-authored-by: Ana B <ana@example.com>\nSigned-off-by: someone@example.com",
  );
  assert.equal(m.subject, "State Verkle Tree");
  assert.equal(m.pr, 39);
  assert.equal(m.body, "");
  assert.deepEqual(m.squashed, ["Eth blocks rpc", "Some improvements... wrapped on", "Done"]);
  assert.deepEqual(m.trailers, [
    { key: "Co-authored-by", name: "Ana B" },
    { key: "Signed-off-by", name: EMAIL_HIDDEN },
  ]);
});

test("a merge commit takes the pull request's title from the body; prose stays Markdown, without addresses", () => {
  const m = parseCommitMessage("Merge pull request #7 from a/b\n\nAdd the lake\n\nSee `x` and mail me@example.org.\n\n- one\n- two");
  assert.equal(m.subject, "Add the lake");
  assert.equal(m.pr, 7);
  assert.equal(m.body, `See \`x\` and mail ${EMAIL_HIDDEN}.\n\n- one\n- two`);
  assert.deepEqual(m.squashed, []);
  assert.deepEqual(m.trailers, []);
});

test("a plain commit: no pull request; a `Key: value` paragraph without a -by trailer is prose", () => {
  const m = parseCommitMessage("fix: x\n\nNote: this is prose\nWhy: because");
  assert.deepEqual([m.subject, m.pr, m.body, m.trailers.length], ["fix: x", null, "Note: this is prose\nWhy: because", 0]);
});

test("one `* ` paragraph is a list in the body, not a squash", () => {
  const m = parseCommitMessage("x\n\nIntro\n\n* only one");
  assert.deepEqual(m.squashed, []);
  assert.equal(m.body, "Intro\n\n* only one");
});

test("pull request links only for GitHub repositories", () => {
  assert.equal(pullRequestUrl("github.com/peerdns/peerd", 39), "https://github.com/peerdns/peerd/pull/39");
  assert.equal(pullRequestUrl("gitlab.com/a/b", 1), null);
});

test("blank lines between items keep one list; another marker starts a new list", () => {
  assert.equal(renderMarkdown("* a\n\n* b\n\n* c").html, "<ul><li>a</li><li>b</li><li>c</li></ul>");
  assert.equal(renderMarkdown("1. a\n\n2. b").html, "<ol><li>a</li><li>b</li></ol>");
  assert.equal((renderMarkdown("- a\n\n* b").html.match(/<ul>/g) ?? []).length, 2);
});
