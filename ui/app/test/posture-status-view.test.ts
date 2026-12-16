// How the page words the gateway's posture status (GetPosture status, status_check, checks). The inputs are
// the expected outputs of testdata/posture-status-cases.json, the table query.PostureOf is tested with: the
// page decides nothing, it maps each gateway status and status_check to a word, a cause and a colour. The
// rule itself is tested in Go (src/query/posture_status_test.go).

import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { create } from "@bufbuild/protobuf";
import { CheckLevel, GetPostureResponseSchema, PostureStatus } from "../src/gen/ahto/security/v1/security_pb.ts";
import { badgeText, feedsTile, feedsTileText, gatewayChecks, NO_REPOSITORIES_TEXT, OLDER_SERVER_TEXT, postureView, statusPhrases, UNKNOWN_STATUS_TEXT, type Level } from "../src/security-data.ts";

type Case = { name: string; status: "looks_safe" | "needs_attention" | "not_checked"; status_check: string };
const table: { cases: Case[] } = JSON.parse(readFileSync(new URL("../../../testdata/posture-status-cases.json", import.meta.url), "utf8"));

const NAMES: Record<string, string> = { vulns: "Findings", code: "Risky code", maintenance: "Maintenance", ownership: "Ownership", feeds: "Advisory data" };
const STATUS = { looks_safe: PostureStatus.LOOKS_SAFE, needs_attention: PostureStatus.NEEDS_ATTENTION, not_checked: PostureStatus.NOT_CHECKED };

/** The response the gateway sends for a case: the check it names is hot, the others good (or all unchecked). */
function response(c: Case, hot: CheckLevel = CheckLevel.WATCH) {
  const level = (key: string) => (key === c.status_check ? hot : c.status === "not_checked" ? CheckLevel.UNCHECKED : CheckLevel.GOOD);
  return create(GetPostureResponseSchema, {
    status: STATUS[c.status],
    statusCheck: c.status_check,
    checks: Object.keys(NAMES).map((key) => ({ key, name: NAMES[key], level: level(key), answer: `${key} answer`, why: `${key} why` })),
  });
}

test("every case of the shared table: the gateway's status is the page's word, and its status_check is the cause", () => {
  for (const c of table.cases) {
    const v = postureView(response(c));
    assert.equal(v.kind, "status", c.name);
    if (c.status === "needs_attention") {
      assert.equal(v.word, "Needs attention", c.name);
      assert.equal(v.level, "watch", c.name);
      assert.deepEqual(v.cause, { label: NAMES[c.status_check], full: `${NAMES[c.status_check]}: ${c.status_check} answer` }, c.name);
      assert.equal(badgeText(v), `Needs attention · ${NAMES[c.status_check]}`, c.name);
    } else {
      assert.equal(v.word, c.status === "looks_safe" ? "Looks safe" : "Not checked yet", c.name);
      assert.equal(v.level, c.status === "looks_safe" ? "good" : "unchecked", c.name);
      assert.deepEqual(v.cause, { label: "", full: "" }, c.name);
      assert.equal(badgeText(v), v.word, c.name);
    }
  }
});

test("the cases cover all three statuses and every check as the driver", () => {
  assert.deepEqual([...new Set(table.cases.map((c) => c.status))].sort(), ["looks_safe", "needs_attention", "not_checked"]);
  assert.deepEqual([...new Set(table.cases.map((c) => c.status_check).filter(Boolean))].sort(), Object.keys(NAMES).sort());
});

test("a check at risk colours the badge at risk; the word stays Needs attention", () => {
  const v = postureView(response({ name: "x", status: "needs_attention", status_check: "vulns" }, CheckLevel.RISK));
  assert.deepEqual([v.word, v.level, v.counts.risk], ["Needs attention", "risk", 1]);
});

test("one person owning the code: 'Needs attention · Ownership', titled with the answer", () => {
  const p = create(GetPostureResponseSchema, {
    status: PostureStatus.NEEDS_ATTENTION,
    statusCheck: "ownership",
    checks: [
      { key: "vulns", name: "Findings", level: CheckLevel.GOOD, answer: "No known flaws" },
      { key: "ownership", name: "Ownership", level: CheckLevel.WATCH, answer: "Bus factor 1 of 4" },
    ],
  });
  const v = postureView(p);
  assert.equal(badgeText(v), "Needs attention · Ownership");
  assert.equal(v.cause.full, "Ownership: Bus factor 1 of 4");
});

test("several hot checks read 'N checks' and the title lists each", () => {
  const p = create(GetPostureResponseSchema, {
    status: PostureStatus.NEEDS_ATTENTION,
    statusCheck: "maintenance",
    checks: [
      { key: "maintenance", name: "Maintenance", level: CheckLevel.RISK, answer: "Unmaintained" },
      { key: "ownership", name: "Ownership", level: CheckLevel.WATCH, answer: "Bus factor 1 of 4" },
    ],
  });
  const v = postureView(p);
  assert.deepEqual([v.level, badgeText(v), v.cause.full], ["risk", "Needs attention · 2 checks", "Maintenance: Unmaintained · Ownership: Bus factor 1 of 4"]);
});

test("gatewayChecks keeps the gateway's levels and sends nothing for no response", () => {
  assert.deepEqual(gatewayChecks(null), []);
  const checks = gatewayChecks(response({ name: "x", status: "needs_attention", status_check: "code" }));
  assert.deepEqual(checks.map((c) => [c.key, c.level]), [["vulns", "good"], ["code", "watch"], ["maintenance", "good"], ["ownership", "good"], ["feeds", "good"]]);
});

test("a gateway that sends no status (older than the page) reads differently from a real 'not checked'", () => {
  const realUnchecked = postureView(response({ name: "x", status: "not_checked", status_check: "" }));
  const older = postureView(create(GetPostureResponseSchema, {}));
  assert.equal(older.kind, "older");
  assert.equal(older.word, OLDER_SERVER_TEXT);
  assert.equal(realUnchecked.word, "Not checked yet");
  assert.notEqual(badgeText(older), badgeText(realUnchecked));
  assert.notEqual(older.kind, realUnchecked.kind);
  assert.match(older.cause.full, /older than the page/);
  assert.equal(realUnchecked.cause.full, "");
  assert.deepEqual(older.checks, []);
  // Neither is a recomputation: an older server with grade A and no status is not "Looks safe".
  assert.notEqual(postureView(create(GetPostureResponseSchema, { grade: 1 })).word, "Looks safe");
});

test("no response yet reads Checking, and a failed read says so", () => {
  assert.deepEqual([postureView(null).kind, postureView(null).word], ["reading", "Checking…"]);
  assert.deepEqual([postureView(null, "boom").kind, postureView(null, "boom").word], ["error", "Not read"]);
});

test("a status the page does not know is its own state: absent and UNSPECIFIED stay 'older server', never looks safe", () => {
  const absent = postureView(create(GetPostureResponseSchema, {}));
  const unspecified = postureView(create(GetPostureResponseSchema, { status: PostureStatus.UNSPECIFIED }));
  assert.equal(absent.kind, "older");
  assert.equal(unspecified.kind, "older");
  assert.equal(unspecified.word, OLDER_SERVER_TEXT);
  for (const status of [99, 4, -1]) {
    const v = postureView(create(GetPostureResponseSchema, { status: status as PostureStatus, grade: 1 }));
    assert.equal(v.kind, "unknown", String(status));
    assert.equal(v.word, UNKNOWN_STATUS_TEXT);
    assert.equal(v.word, "Status not recognised");
    assert.equal(v.level, "unchecked");
    assert.match(v.cause.full, /does not know this status yet; update the page/);
    assert.notEqual(v.word, "Looks safe");
    assert.notEqual(v.level, "good");
    assert.notEqual(v.word, OLDER_SERVER_TEXT);
    assert.doesNotMatch(badgeText(v), /Looks safe|older server/);
  }
});

test("Home's feeds tile shows the gateway's feeds check: good, stale, and the older server", () => {
  const withFeeds = (level: CheckLevel, answer: string, others: CheckLevel = CheckLevel.GOOD) =>
    create(GetPostureResponseSchema, {
      status: PostureStatus.LOOKS_SAFE,
      checks: [
        { key: "vulns", name: "Findings", level: others, answer: "none", why: "" },
        { key: "feeds", name: "Advisory data", level, answer, why: "why" },
      ],
    });
  const good = feedsTile([withFeeds(CheckLevel.GOOD, "Feeds fresh")]);
  assert.deepEqual(good.kind === "check" && [good.check.level, good.check.answer, good.check.name], ["good", "Feeds fresh", "Advisory data"]);
  assert.equal(feedsTileText(good, false), "Feeds fresh");
  const stale = feedsTile([withFeeds(CheckLevel.WATCH, "Stale")]);
  assert.deepEqual(stale.kind === "check" && [stale.check.level, feedsTileText(stale, false)], ["watch", "Stale"]);
  const never = feedsTile([withFeeds(CheckLevel.UNCHECKED, "Never synced")]);
  assert.equal(never.kind === "check" && never.check.level, "unchecked");
  // Lake-wide: the first posture that has the check gives it, whichever repository is first; a failed read is skipped.
  assert.deepEqual(feedsTile([null, withFeeds(CheckLevel.WATCH, "Stale"), withFeeds(CheckLevel.GOOD, "x")]), stale);
  // An older server sends no checks: the same state the Security page calls older, never a recomputed level.
  const older = feedsTile([create(GetPostureResponseSchema, {})]);
  assert.equal(older.kind, "older");
  assert.equal(feedsTileText(older, false), OLDER_SERVER_TEXT);
  assert.equal(postureView(create(GetPostureResponseSchema, {})).word, OLDER_SERVER_TEXT);
  assert.equal(feedsTile(null).kind, "reading");
  assert.equal(feedsTile([null]).kind, "error");
});

test("statusPhrases: the verb agrees with the count, worst first, risk and watch are one status", () => {
  assert.deepEqual(statusPhrases([]), []);
  assert.deepEqual(statusPhrases(["risk"]), ["1 needs attention"]);
  assert.deepEqual(statusPhrases(["risk", "watch"]), ["2 need attention"]);
  assert.deepEqual(statusPhrases(["good"]), ["1 looks safe"]);
  assert.deepEqual(statusPhrases(["good", "good", "good"]), ["3 look safe"]);
  assert.deepEqual(statusPhrases(["unchecked"]), ["1 not checked yet"]);
  assert.deepEqual(statusPhrases(["unchecked", "unchecked"]), ["2 not checked yet"]);
});

test("the tile line for a mix: 4 need attention · 3 look safe, one headline and no repeated words", () => {
  const levels: Level[] = ["risk", "risk", "watch", "watch", "good", "good", "good"];
  const line = statusPhrases(levels);
  assert.equal(line.join(" · "), "4 need attention · 3 look safe");
  assert.equal(new Set(line.map((x) => x.replace(/^\d+ /, ""))).size, line.length);
});

test("a row's visible cause is the badge's: one check by name, several as a count, none as the bare word", () => {
  const view = (levels: Partial<Record<string, CheckLevel>>) =>
    postureView(
      create(GetPostureResponseSchema, {
        status: PostureStatus.NEEDS_ATTENTION,
        statusCheck: "ownership",
        checks: Object.keys(NAMES).map((key) => ({ key, name: NAMES[key], level: levels[key] ?? CheckLevel.GOOD, answer: `${key} answer`, why: "" })),
      }),
    );
  assert.equal(badgeText(view({ ownership: CheckLevel.WATCH })), "Needs attention · Ownership");
  assert.equal(badgeText(view({ ownership: CheckLevel.WATCH, vulns: CheckLevel.RISK })), "Needs attention · 2 checks");
  assert.equal(badgeText(view({})), "Needs attention");
});

test("a gateway with no repository is neither an error nor a level: feedsTile says none, and the words are the empty-lake words", () => {
  assert.deepEqual(feedsTile([]), { kind: "none" });
  assert.equal(feedsTileText({ kind: "none" }, false), "No repositories yet");
  assert.equal(NO_REPOSITORIES_TEXT, "No repositories yet");
  assert.deepEqual(statusPhrases([]), []);
  // every posture failed to read is still an error, not none
  assert.deepEqual(feedsTile([null]), { kind: "error" });
});
