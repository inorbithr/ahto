// The lake's totals in src/lake-data.ts. Written for ahto on 2026-11-24.
import assert from "node:assert/strict";
import { test } from "node:test";
import { plausibleMs } from "../src/format.ts";
import { busiest, cardMonths, hostOf, hotSpotsOf, lakeLine, latestOf, mergePeople, monthlyLine, monthPoints, nameKey, peopleOf, totalsOf, troubleOf, type RepoLake } from "../src/lake-data.ts";

const at = (s: string) => Date.parse(s);

const repo = (name: string, over: Partial<RepoLake> = {}): RepoLake => ({
  repo: name,
  branch: "refs/heads/main",
  format: "sha1",
  commit: "c".repeat(40),
  months: [],
  people: [],
  filesTotal: 0,
  bytes: 0,
  lines: 0,
  folders: 0,
  top: [],
  latest: [],
  ...over,
});

const a = repo("github.com/a/one", {
  months: [
    { start: at("2024-01-01T00:00:00Z"), commits: 3, authors: 2 },
    { start: at("2024-02-01T00:00:00Z"), commits: 5, authors: 1 },
  ],
  people: [
    { name: "Ana", email: "ana@x.org", commits: 6, first: at("2024-01-03T00:00:00Z"), last: at("2024-02-20T00:00:00Z") },
    { name: "Bo", email: "bo@x.org", commits: 2, first: at("2024-01-05T00:00:00Z"), last: at("2024-01-06T00:00:00Z") },
  ],
  top: [
    { path: "go.mod", size: 100, lines: 5, commits: 4, authors: 2, last: at("2024-02-01T00:00:00Z") },
    { path: "cmd/run/main.go", size: 900, lines: 40, commits: 7, authors: 1, last: at("2024-02-20T00:00:00Z") },
    { path: "cmd/tool/x.go", size: 0, lines: 0, commits: 0 },
  ],
  filesTotal: 3,
  bytes: 1000,
  folders: 3,
  latest: [{ repo: "github.com/a/one", commit: "1", author: "Ana", time: at("2024-02-20T00:00:00Z"), subject: "run: faster" }],
});
const b = repo("/Users/me/two", {
  months: [{ start: at("2023-06-01T00:00:00Z"), commits: 2, authors: 1 }],
  people: [{ name: "Ana B", email: "ANA@x.org", commits: 2, first: at("2023-06-10T00:00:00Z"), last: at("2023-06-11T00:00:00Z") }],
  top: [{ path: "README", size: 50, lines: 2, commits: 7, authors: 1, last: at("2023-06-11T00:00:00Z") }],
  filesTotal: 1,
  bytes: 50,
  latest: [{ repo: "/Users/me/two", commit: "2", author: "Ana B", time: at("2023-06-11T00:00:00Z"), subject: "start" }],
});

test("totalsOf adds the repositories up, counting each person once by email", () => {
  const t = totalsOf([a, b]);
  assert.deepEqual(t, {
    repos: 2,
    changes: 10,
    people: { n: 2, exact: true },
    files: 4,
    size: 1050,
    first: at("2023-06-10T00:00:00Z"),
    last: at("2024-02-20T00:00:00Z"),
    lastBy: "Ana",
  });
});

test("totalsOf has no people when the lake does not serve them, and an empty lake is all zeros", () => {
  assert.equal(totalsOf([{ ...a, people: null }]).people, null);
  assert.deepEqual(totalsOf([]), { repos: 0, changes: 0, people: null, files: 0, size: 0, first: undefined, last: undefined, lastBy: undefined });
});

test("peopleOf merges a person across repositories and widens their span", () => {
  const ana = peopleOf([a, b])![0];
  assert.equal(ana.commits, 8);
  assert.equal(ana.first, at("2023-06-10T00:00:00Z"));
  assert.equal(ana.last, at("2024-02-20T00:00:00Z"));
  // The repository they commit to most, where the person card's questions open.
  assert.equal(ana.repo, a.repo);
});

test("mergePeople joins one email under two names and one name under two emails, and a row that bridges both", () => {
  const p = (name: string, email: string, commits: number) => ({ name, email, commits });
  assert.deepEqual(
    mergePeople([p("Eli", "eli@a.org", 3), p("Eli", "eli@b.org", 2), p("Bo", "bo@x.org", 1)]).map((x) => `${x.name}:${x.commits}`),
    ["Eli:5", "Bo:1"],
  );
  // "Ann" (ann@a) and "Ann Lee" (lee@b) look apart until a row with Ann Lee's name and ann@a's email joins them.
  assert.deepEqual(
    mergePeople([p("Ann", "ann@a.org", 4), p("Ann Lee", "lee@b.org", 2), p("Ann Lee", "ANN@a.org", 1), p("Bo", "bo@x.org", 5)]).map((x) => `${x.name}:${x.commits}`),
    ["Ann:7", "Bo:5"],
  );
});

test("mergePeople joins one name written with and without an accent, keeping every spelling and the profile", () => {
  const gh = { forge: "github", login: "ann", url: "https://github.com/ann" };
  const rows = mergePeople([
    { name: "Ann Lee", email: "ann@work.org", commits: 5 },
    { name: "Ann  Lée", email: "1+ann@users.noreply.github.com", commits: 3, profile: gh },
    { name: "Bo", email: "bo@x.org", commits: 1 },
  ]);
  assert.deepEqual(rows.map((x) => `${x.name}:${x.commits}`), ["Ann Lee:8", "Bo:1"]);
  assert.deepEqual(rows[0]!.names, ["Ann Lee", "Ann  Lée"]);
  assert.deepEqual(rows[0]!.profile, gh);
  assert.equal(rows[1]!.names, undefined);
  assert.equal(nameKey(" ANN   Lée "), "ann lee");
});

test("mergePeople keeps authors with no name apart and carries the first forge profile it sees", () => {
  const gh = { forge: "github", login: "eli", url: "https://github.com/eli" };
  // The public demo hides emails, so nameless authors arrive with neither; nothing says two of them are one person.
  const rows = mergePeople([
    { name: "", email: "", commits: 9 },
    { name: "Eli", email: "", commits: 3 },
    { name: " ", email: "", commits: 4 },
    { name: "Eli", email: "", commits: 2, profile: gh },
    { name: "", email: "x@a.org", commits: 1 },
    { name: "", email: "X@a.org", commits: 1 },
  ]);
  assert.deepEqual(rows.map((x) => `${x.name.trim() || "-"}:${x.commits}`), ["-:9", "Eli:5", "-:4", "-:2"]);
  assert.deepEqual(rows[1]!.profile, gh);
});

test("hotSpotsOf ranks files by their commits, the latest first among equals, and skips untouched ones", () => {
  assert.deepEqual(
    hotSpotsOf([a, b]).map((h) => `${h.repo}:${h.path}:${h.commits}`),
    ["github.com/a/one:cmd/run/main.go:7", "/Users/me/two:README:7", "github.com/a/one:go.mod:4"],
  );
});

test("latestOf is newest first across repositories", () => {
  assert.deepEqual(latestOf([b, a]).map((l) => l.commit), ["1", "2"]);
});

test("busiest is the month with most commits", () => {
  assert.equal(busiest(a.months)?.commits, 5);
  assert.equal(busiest([]), undefined);
});

test("hostOf names the host of a URL repository and this Mac for a folder", () => {
  assert.equal(hostOf("github.com/golang/example"), "github.com");
  assert.equal(hostOf("/Users/me/two"), "this Mac");
});

test("troubleOf: an older ahto is a gentle note with what to do; any other failure says what the server said", () => {
  assert.equal(troubleOf({}), null);
  const old = troubleOf({ error: "no route matches the path", outdated: true });
  assert.equal(old?.tone, "warn");
  assert.equal(old?.title, "Needs a newer ahto");
  assert.match(old?.text ?? "", /Restart ahto/);
  assert.deepEqual(troubleOf({ error: "permission denied" }), { tone: "bad", title: "Could not be read", text: "permission denied" });
});

test("monthlyLine drops the month still running, so a row's line does not dive (2026-12-01)", () => {
  const dec1 = Date.UTC(2026, 11, 1, 3);
  const values = (l: { points: { value: number }[]; partial: boolean }) => ({ values: l.points.map((p) => p.value), partial: l.partial });
  // 36 months from 2023-12 end with 2026-11 here: all whole, nothing dropped.
  assert.deepEqual(values(monthlyLine([5, 6, 7], "2026-09", dec1)), { values: [5, 6, 7], partial: false });
  // Ending with 2026-12, the running month: it goes.
  assert.deepEqual(values(monthlyLine([5, 6, 7, 1], "2026-09", dec1)), { values: [5, 6, 7], partial: false });
  // Fewer than two whole months keep the running one, marked partial (drawn dashed).
  assert.deepEqual(values(monthlyLine([5, 1], "2026-11", dec1)), { values: [5, 1], partial: true });
  assert.equal(monthlyLine([5, 1], "2026-11", dec1).points[1].start, Date.UTC(2026, 11, 1));
  // No first month: the months cannot be placed on a time axis, so no line.
  assert.deepEqual(monthlyLine([5, 6, 1], "", dec1), { points: [], partial: false });
});

test("cardMonths gives the last 36 whole months", () => {
  const now = Date.UTC(2026, 11, 1, 3);
  const months = Array.from({ length: 40 }, (_, i) => ({ start: Date.UTC(2023, 8 + i, 1), commits: i, authors: 1 }));
  const r = { months } as unknown as RepoLake;
  const { months: got, partial } = cardMonths(r, now);
  assert.equal(got.length, 36);
  assert.equal(partial, false);
  assert.equal(new Date(got[got.length - 1].start).toISOString().slice(0, 7), "2026-11");
  // A repository started 2026-11: one whole month, so the running one stays, partial (dashed, "so far").
  const young = { months: months.slice(-2).map((m, i) => ({ ...m, start: Date.UTC(2026, 10 + i, 1) })) } as unknown as RepoLake;
  assert.deepEqual(cardMonths(young, now).partial, true);
});

test("monthPoints dates each month from the first, across a year end", () => {
  assert.deepEqual(monthPoints("2023-11", [1, 2, 3]), [
    { start: Date.UTC(2023, 10, 1), value: 1 },
    { start: Date.UTC(2023, 11, 1), value: 2 },
    { start: Date.UTC(2024, 0, 1), value: 3 },
  ]);
  assert.deepEqual(monthPoints("", [1]), []);
});

// A commit authored at the epoch (torvalds/linux has one at 1970-01-01T00:00:01Z) is not the day the lake began.
test("Home's line leaves out a since that is the epoch, a zero or a missing time", () => {
  const people = (first?: number) => [{ name: "Ursula", email: "u@x.org", commits: 58, first, last: at("2008-12-25T12:39:47Z") }];
  const months = [{ start: at("2024-01-01T00:00:00Z"), commits: 3, authors: 1 }];
  const lake = (first?: number, kept = months) =>
    totalsOf([repo("github.com/a/linux", { months: kept, people: people(first), latest: [{ commit: "a".repeat(40), time: at("2024-01-20T00:00:00Z"), author: "Ann", subject: "s" } as never] })]);
  for (const first of [1000, 0, undefined, at("1970-01-01T00:00:01Z"), -5, NaN]) {
    const line = lakeLine(lake(first, []));
    assert.ok(!line.includes("1970") && !line.includes("since"), `${first}: ${line}`);
    // With its months known, the lake began in its first month with a commit.
    assert.match(lakeLine(lake(first)), /since Jan 1, 2024/);
  }
  // The earliest plausible time wins over the epoch one, and a real day is still written.
  const mixed = totalsOf([repo("github.com/a/linux", { months, people: [...people(1000), ...people(at("1996-05-15T22:44:44Z"))] })]);
  assert.match(lakeLine(mixed), /since May 15, 1996/);
  assert.equal(plausibleMs(at("1972-07-19T00:05:45Z")), at("1972-07-19T00:05:45Z"));
});
