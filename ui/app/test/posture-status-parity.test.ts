// The UI's posture status rule against the gateway's case table (testdata/posture-status-cases.json, the
// table query.PostureOf is tested with). Until the TypeScript copy is removed (#1419) both must give the same
// status for every case. The test builds the page's checks the way views/security.tsx does (useSafety,
// useChecks) and reads the level from safety(); it does not edit or loosen the table.
//
// Status mapping, Go -> TypeScript level: needs_attention -> risk or watch (both read "Needs attention"),
// looks_safe -> good, not_checked -> unchecked.
//
// Known, deliberate differences (not asserted):
// - Wording: Go's status is a code (looks_safe, ...); the TS word is LEVEL_TEXT. The page's levelWord() says
//   "Not checked" or "Checking…" for unchecked (its own function, not exported); LEVEL_TEXT says "Not checked yet".
//   The word is asserted only for needs_attention and looks_safe.
// - status_check shape: Go names the first check at the worst level (order vulns, code, maintenance,
//   ownership, feeds). The TS badge (badgeCause) names the one check at risk or watch, or "N checks" when
//   several are. It is compared only where exactly one check is hot. Where more are hot it is asserted
//   that Go's check is among them. In the cases below the TS badge says "N checks":
//     - the feeds cap makes the findings check watch as well as the feeds check: "feeds stale over A";
//       "feeds stale over B (findings check is watch first)", "feeds stale over C";
//     - "risk beats watch": maintenance risk and findings watch; Go names the worst (maintenance), the TS
//       badge lists both;
//     - "first watch in check order": findings watch and ownership watch.
//   These five are the only cases with several hot checks (the test fails if the set changes size).

import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { FeedState } from "../src/gen/ahto/security/v1/security_pb.ts";
import {
  badgeCause,
  busFactor,
  codeCheck,
  feedsCheck,
  findingsCheck,
  LEVEL_TEXT,
  maintenanceCheck,
  ownershipCheck,
  safety,
  type Check,
  type Level,
} from "../src/security-data.ts";
import { upkeepState } from "../src/workbench-data.ts";

type Case = {
  name: string;
  grade: string;
  code: {
    files: number;
    secrets: number;
    sensitive: number;
    truncated: boolean;
  };
  upkeep: { months_idle: number; active_commits: number[] } | null;
  feeds: "synced" | "stale" | "never";
  failed_feeds: number;
  status: "looks_safe" | "needs_attention" | "not_checked";
  status_check: string;
};

const table: { cases: Case[] } = JSON.parse(
  readFileSync(
    new URL("../../../testdata/posture-status-cases.json", import.meta.url),
    "utf8",
  ),
);

/** Go's status as the TS levels that mean it. */
const LEVELS_OF: Record<Case["status"], readonly Level[]> = {
  needs_attention: ["risk", "watch"],
  looks_safe: ["good"],
  not_checked: ["unchecked"],
};
const WORD: Partial<Record<Case["status"], string>> = {
  needs_attention: "Needs attention",
  looks_safe: "Looks safe",
};
const FEEDS: Record<Case["feeds"], FeedState> = {
  synced: FeedState.SYNCED,
  stale: FeedState.STALE,
  never: FeedState.NEVER_SYNCED,
};
const NOW = Date.UTC(2026, 11, 10);

/** The page's checks for a case: views/security.tsx useSafety and security-overview.tsx useChecks. */
function checksOf(c: Case): { checks: Check[]; feeds: FeedState } {
  const feeds = FEEDS[c.feeds];
  const posture = {
    grade: "ABCDEF".indexOf(c.grade) + 1,
    gradeReason: "",
    findings: 0,
    kev: 0,
    fixable: 0,
    feeds,
    byKind: [
      { value: "secret", count: c.code.secrets },
      { value: "sensitive_file", count: c.code.sensitive },
    ],
    code: { files: c.code.files, skipped: 0, truncated: c.code.truncated },
  };
  const up = c.upkeep;
  const state =
    up === null
      ? null
      : up.months_idle < 0
        ? ("unknown" as const)
        : upkeepState(up.months_idle);
  const active = (up?.active_commits ?? []).map((commits, i) => ({
    name: `p${i}`,
    commits,
  }));
  const rows = [0, 1, 2].map((i) => ({
    name: `feed${i}`,
    status: i < c.failed_feeds ? "failed" : "ok",
    error: i < c.failed_feeds ? "boom" : undefined,
    fetched: NOW,
  }));
  const checks: Check[] = [
    findingsCheck(posture),
    maintenanceCheck(state, ""),
    up
      ? ownershipCheck(busFactor(active), active.length)
      : {
          key: "ownership",
          name: "Ownership",
          level: "unchecked",
          answer: "Reading…",
          why: "",
        },
    codeCheck(posture),
    feedsCheck(rows, NOW, { feeds, synced: NOW }),
  ];
  // The page's order is findings, maintenance, ownership, code, feeds; Go's is vulns, code, maintenance,
  // ownership, feeds. Put them in Go's order so the first hot check is comparable.
  const order = ["vulns", "code", "maintenance", "ownership", "feeds"];
  checks.sort((a, b) => order.indexOf(a.key) - order.indexOf(b.key));
  return { checks, feeds };
}

test("the case table has the 31 cases", () => {
  assert.equal(table.cases.length, 31);
});

let compared = 0;
const multi: string[] = [];

for (const c of table.cases) {
  test(`posture status: ${c.name}`, () => {
    const { checks, feeds } = checksOf(c);
    const s = safety(checks, feeds);
    assert.ok(
      LEVELS_OF[c.status].includes(s.level),
      `${c.name}: Go says ${c.status}, TS level is ${s.level}`,
    );
    const word = WORD[c.status];
    if (word) assert.equal(LEVEL_TEXT[s.level], word);

    const cause = badgeCause(checks);
    const hot = checks.filter((k) => k.level === "risk" || k.level === "watch");
    if (c.status !== "needs_attention") {
      assert.equal(c.status_check, "");
      return;
    }
    assert.ok(
      hot.some((k) => k.key === c.status_check),
      `${c.name}: Go names ${c.status_check}, TS hot checks are ${hot.map((k) => k.key)}`,
    );
    if (hot.length === 1) {
      assert.equal(cause.label, hot[0].name);
      assert.equal(hot[0].key, c.status_check);
      compared++;
    } else {
      multi.push(c.name);
      assert.equal(cause.label, `${hot.length} checks`);
    }
  });
}

test("status_check is compared where the badge names one check", () => {
  assert.equal(
    compared + multi.length,
    table.cases.filter((c) => c.status === "needs_attention").length,
  );
  console.log(
    `status_check compared exactly: ${compared}; badge says "N checks": ${multi.length} (${multi.join("; ")})`,
  );
});
