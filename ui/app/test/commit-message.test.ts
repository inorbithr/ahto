// src/commit-message.ts and the loose lists of src/markdown-render.ts, for the commit page (2026-11-24).
import assert from "node:assert/strict";
import { test } from "node:test";
import { EMAIL_HIDDEN, linkRefs, parseCommitMessage, pullRequestUrl, reviewedOn } from "../src/commit-message.ts";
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
  assert.equal(pullRequestUrl("github.com/examplecorp/ledgerd", 39), "https://github.com/examplecorp/ledgerd/pull/39");
  assert.equal(pullRequestUrl("gitlab.com/a/b", 1), null);
});

test("blank lines between items keep one list; another marker starts a new list", () => {
  assert.equal(renderMarkdown("* a\n\n* b\n\n* c").html, "<ul><li>a</li><li>b</li><li>c</li></ul>");
  assert.equal(renderMarkdown("1. a\n\n2. b").html, "<ol><li>a</li><li>b</li></ol>");
  assert.equal((renderMarkdown("- a\n\n* b").html.match(/<ul>/g) ?? []).length, 2);
});

// golang/go fcca25d as the demo serves it in public mode (2026-11-27): Gerrit trailers with masked addresses.
test("Gerrit trailers: masked addresses go, a person's second vote is one row, Reviewed-on is the review's address", () => {
  const m = parseCommitMessage(
    [
      "doc/next: delete",
      "",
      "For #80959.",
      "",
      "Change-Id: I95e97c8ccd504cf655273a6d60e38d38dfc26875",
      "Reviewed-on: https://go-review.googlesource.com/c/go/+/867623",
      "Auto-Submit: Gopher Robot <[email hidden]>",
      "LUCI-TryBot-Result: [email hidden] <[email hidden]>",
      "Reviewed-by: Dmitri Shuralyov <[email hidden]>",
      "Reviewed-by: Hongxiang Jiang <[email hidden]>",
      "Reviewed-by: Dmitri Shuralyov <[email hidden]>",
    ].join("\n"),
  );
  assert.deepEqual(m.trailers, [
    { key: "Change-Id", name: "I95e97c8ccd504cf655273a6d60e38d38dfc26875" },
    { key: "Reviewed-on", name: "https://go-review.googlesource.com/c/go/+/867623", url: "https://go-review.googlesource.com/c/go/+/867623" },
    { key: "Auto-Submit", name: "Gopher Robot" },
    { key: "LUCI-TryBot-Result", name: EMAIL_HIDDEN },
    { key: "Reviewed-by", name: "Dmitri Shuralyov" },
    { key: "Reviewed-by", name: "Hongxiang Jiang" },
  ]);
  assert.equal(reviewedOn(m), "https://go-review.googlesource.com/c/go/+/867623");
  assert.equal(m.body, "For #80959.");
  assert.doesNotMatch(JSON.stringify(m), /\[email hidden\]|@/);
});

test("references link to the forge; code, links and other repositories' hosts are left alone", () => {
  assert.equal(linkRefs("For #80959.", "github.com/golang/go"), "For [#80959](https://github.com/golang/go/issues/80959).");
  assert.equal(linkRefs("Fixes golang/go#1, see (#2)", "github.com/a/b"), "Fixes [golang/go#1](https://github.com/golang/go/issues/1), see ([#2](https://github.com/a/b/issues/2))");
  const kept = "`#3` and\n```\n#4\n```\nand [#5](https://x) and https://x/#6 and a#7";
  assert.equal(linkRefs(kept, "github.com/a/b"), kept);
  assert.equal(linkRefs("in CL 866044.", "go.googlesource.com/go", "https://go-review.googlesource.com/c/go/+/867623"), "in [CL 866044](https://go-review.googlesource.com/c/866044).");
  assert.equal(linkRefs("#9 and CL 123", "gitlab.com/a/b"), "#9 and CL 123");
});
