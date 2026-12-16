// The SQL designer's model in src/query-data.ts. Written for ahto on 2026-11-24.
import assert from "node:assert/strict";
import { test } from "node:test";
import { EMPTY, STARTERS, explain, fits, joinsFor, maskRows, outputNames, parseSql, readTyped, schemaOf, settle, toSql, withFilter, withGroup, withPick, withSort, withTable, withoutTable, type Design } from "../src/query-data.ts";

// A few of the lake's tables as [table, column, type]; asJson gives them GetSchema's shape.
const rows = [
  ["commits", "commit_oid", "VARCHAR"],
  ["commits", "tree_oid", "VARCHAR"],
  ["commits", "author_name", "VARCHAR"],
  ["commits", "author_email", "VARCHAR"],
  ["commits", "author_raw", "BLOB"],
  ["commits", "author_ts", "BIGINT"],
  ["commits", "message", "VARCHAR"],
  ["changes", "commit_oid", "VARCHAR"],
  ["changes", "path", "VARCHAR"],
  ["changes", "new_oid", "VARCHAR"],
  ["file_versions", "path", "VARCHAR"],
  ["file_versions", "blob_oid", "VARCHAR"],
  ["file_versions", "is_test", "BOOLEAN"],
  ["blobs", "blob_oid", "VARCHAR"],
  ["blobs", "size", "BIGINT"],
  ["path_changes", "path", "VARCHAR"],
  ["path_changes", "commit_oid", "VARCHAR"],
  ["symbols", "kind", "VARCHAR"],
  ["symbols", "exported", "BOOLEAN"],
  ["languages", "language", "VARCHAR"],
];
/** GET /v1/source/schema's JSON for [table, column, type] rows, tables in first-seen order. */
const asJson = (rs: string[][]) => {
  const by = new Map<string, { name: string; type: string; description: string }[]>();
  for (const [t, c, ty] of rs) by.set(t, [...(by.get(t) ?? []), { name: c, type: ty, description: `${c} of ${t}` }]);
  return { tables: [...by].map(([name, columns]) => ({ name, columns })) };
};
const s = schemaOf(asJson(rows));

test("schemaOf reads GetSchema's tables in order, keeps descriptions and drops the private columns", () => {
  const c = s.find((t) => t.name === "commits")!;
  assert.deepEqual(c.columns.map((x) => x.name), ["commit_oid", "tree_oid", "author_name", "author_ts", "message"]);
  assert.equal(c.columns[0].description, "commit_oid of commits");
  assert.deepEqual(s.map((t) => t.name), ["commits", "changes", "file_versions", "blobs", "path_changes", "symbols", "languages"]);
});

test("schemaOf skips what is not GetSchema's shape", () => {
  assert.deepEqual(schemaOf(null), []);
  assert.deepEqual(schemaOf({ columns: ["table_name"], rows: [["fp_chain", "chain", "BIGINT"]] }), []);
  assert.deepEqual(schemaOf({ tables: [{ name: "" }, { name: "t", columns: [{ name: 3 }, { name: "a", type: "INT" }] }] }), [
    { name: "t", columns: [{ name: "a", type: "INT" }] },
  ]);
});

test("maskRows hides private columns and emails inside text", () => {
  const out = maskRows(["author_email", "message", "n"], [["a@b.io", "Signed-off-by: A <a.b@ex.com>", 3], [null, "no mail", 4]]);
  assert.deepEqual(out, [["hidden", "Signed-off-by: A <[email hidden]>", 3], [null, "no mail", 4]]);
});

test("maskRows keeps the host and path of a URL with redacted userinfo", () => {
  // The same cases as TestHideEmails in src/query.
  const cases: [string, string][] = [
    ["https://***@example.com/r.git", "https://***@example.com/r.git"],
    ["https://x-access-token:***@example.com/r.git", "https://x-access-token:***@example.com/r.git"],
    ["mail a.b@example.com now", "mail [email hidden] now"],
    ["git@github.com:o/r.git", "[email hidden]:o/r.git"],
    ["https://user@example.com/r.git", "https://[email hidden]/r.git"],
    ["by 名前@example.jp", "by [email hidden]"],
  ];
  for (const [in_, want] of cases) assert.equal(maskRows(["t"], [[in_]])[0][0], want, in_);
});

test("toSql: a single table stays unqualified; aggregates group by the plain columns", () => {
  const d = STARTERS[0].design;
  assert.equal(
    toSql(d, s),
    "SELECT strftime(to_timestamp(author_ts), '%Y-%m') AS month,\n       count(*) AS commits\nFROM commits\nGROUP BY strftime(to_timestamp(author_ts), '%Y-%m')\nORDER BY month\nLIMIT 1000",
  );
  assert.equal(toSql(EMPTY, s), "");
  assert.equal(toSql({ ...EMPTY, from: "commits" }, s), "SELECT *\nFROM commits\nLIMIT 100");
});

test("toSql: joins qualify names; filters write the right literal per kind", () => {
  const d: Design = {
    ...EMPTY,
    from: "file_versions",
    joins: [{ table: "blobs", left: { table: "file_versions", column: "blob_oid" }, column: "blob_oid", outer: true }],
    picks: [{ table: "file_versions", column: "path", agg: "", grain: "" }, { table: "blobs", column: "size", agg: "", grain: "" }],
    filters: [
      { table: "file_versions", column: "is_test", op: "=", value: "TRUE" },
      { table: "blobs", column: "size", op: ">=", value: "1000" },
      { table: "file_versions", column: "path", op: "contains", value: "_test" },
      { table: "file_versions", column: "path", op: "=", value: "it's" },
    ],
    sorts: [{ key: "size", desc: true }],
    limit: 10,
  };
  assert.equal(
    toSql(d, s),
    [
      "SELECT file_versions.path,\n       blobs.size",
      "FROM file_versions",
      "LEFT JOIN blobs ON file_versions.blob_oid = blobs.blob_oid",
      "WHERE file_versions.is_test = true\n  AND blobs.size >= 1000\n  AND file_versions.path ILIKE '%\\_test%' ESCAPE '\\'\n  AND file_versions.path = 'it''s'",
      "ORDER BY blobs.size DESC",
      "LIMIT 10",
    ].join("\n"),
  );
  assert.deepEqual(parseSql(toSql(d, s), s), { ...d, filters: d.filters.map((f) => (f.value === "TRUE" ? { ...f, value: "true" } : f)) });
});

test("every starter fits the schema it was written for and reads back to itself", () => {
  const all = schemaOf(asJson([...rows, ["symbols", "x", "INT"]]));
  for (const st of STARTERS) {
    assert.ok(fits(st.design, all), st.title);
    assert.deepEqual(parseSql(toSql(st.design, all), all), st.design, st.title);
  }
});

test("parseSql reads simple hand edits and refuses what the builder cannot show", () => {
  assert.deepEqual(parseSql("select author_name from commits where author_ts >= 1700000000 limit 5;", s), {
    ...EMPTY,
    from: "commits",
    picks: [{ table: "commits", column: "author_name", agg: "", grain: "" }],
    filters: [{ table: "commits", column: "author_ts", op: ">=", value: "1700000000" }],
    limit: 5,
  });
  const t = parseSql("SELECT count(*) FROM commits WHERE to_timestamp(author_ts) < DATE '2024-01-01'", s)!;
  assert.deepEqual(t.filters, [{ table: "commits", column: "author_ts", op: "<", value: "2024-01-01" }]);
  assert.equal(t.limit, 0);
  for (const bad of [
    "SELECT author_name, count(*) FROM commits",
    "SELECT author_name, count(*) FROM commits GROUP BY author_name HAVING count(*) > 2",
    "SELECT author_name, count(*) FROM commits GROUP BY message",
    "SELECT * FROM nowhere",
    "SELECT * FROM commits c",
    "SELECT * FROM commits LIMIT 5 OFFSET 10",
    "SELECT * FROM commits ORDER BY 1 WHERE true",
    "SELECT * FROM commits UNION SELECT * FROM commits",
    "SELECT DISTINCT ON (author_name) * FROM commits",
    "WITH x AS (SELECT 1) SELECT * FROM x",
    "SELECT 'unterminated FROM commits",
    "SELECT * FROM commits /* open",
  ])
    assert.equal(parseSql(bad, s), null, bad);
});

/** SQL as the builder writes it reads back to the same design, and that design writes the same SQL. */
const roundTrip = (sql: string) => {
  const d = parseSql(sql, s);
  assert.ok(d, sql);
  assert.equal(toSql(d, s), sql);
  return d;
};

test("SELECT * with ORDER BY any column and LIMIT, built and read back", () => {
  const d = withSort(s, EMPTY, { table: "commits", column: "author_ts" })!;
  assert.deepEqual(d.picks, []);
  const sql = toSql({ ...d, sorts: [{ ...d.sorts[0], desc: true }], limit: 20 }, s);
  assert.equal(sql, "SELECT *\nFROM commits\nORDER BY author_ts DESC\nLIMIT 20");
  assert.deepEqual(roundTrip(sql).sorts, [{ key: "", desc: true, ref: { table: "commits", column: "author_ts" } }]);
  assert.deepEqual(explain(parseSql(sql, s)!).map((l) => l.text), ["Show every column.", "Read the rows of commits.", "Sort by author_ts, largest first.", "Stop after 20 rows."]);
  // A sort under SELECT * goes with its table.
  const j = withSort(s, d, { table: "changes", column: "path" })!;
  assert.equal(j.joins[0].table, "changes");
  assert.deepEqual(withoutTable(j, "changes").sorts, d.sorts);
});

test("a join with GROUP BY, DISTINCT, and GROUP BY ALL or by position", () => {
  const d = roundTrip(
    "SELECT changes.path,\n       count(*) AS commits\nFROM commits\nJOIN changes ON commits.commit_oid = changes.commit_oid\nWHERE commits.author_ts >= 1700000000\nGROUP BY changes.path\nORDER BY commits DESC\nLIMIT 10",
  );
  assert.equal(d.joins[0].table, "changes");
  assert.deepEqual(d.sorts, [{ key: "commits", desc: true }]);
  for (const g of ["ALL", "1", "path", "changes.path"])
    assert.deepEqual(parseSql(`SELECT changes.path, count(*) FROM commits JOIN changes ON commits.commit_oid = changes.commit_oid GROUP BY ${g}`, s)?.picks.length, 2, g);
  const u = roundTrip("SELECT DISTINCT author_name\nFROM commits\nORDER BY author_name\nLIMIT 100");
  assert.equal(u.distinct, true);
  assert.equal(explain(u)[0].clause, "SELECT DISTINCT");
});

test("free-form parts: an expression, a condition and a sort the builder has no control for are kept as written", () => {
  const sql = [
    "SELECT author_name,",
    "       length(message) AS chars,",
    "       CASE WHEN author_ts > 0 THEN 'new' ELSE 'old' END",
    "FROM commits",
    "WHERE message ILIKE '%fix%'\n  AND (author_name = 'a' OR author_name = 'b')\n  AND author_ts BETWEEN 1 AND 2",
    "ORDER BY chars DESC, lower(author_name), author_ts DESC NULLS LAST",
    "LIMIT 50",
  ].join("\n");
  const d = parseSql(sql, s)!;
  assert.deepEqual(d.picks.map((p) => p.expr ?? p.column), ["author_name", "length(message)", "CASE WHEN author_ts > 0 THEN 'new' ELSE 'old' END"]);
  assert.equal(d.picks[1].as, "chars");
  assert.deepEqual(d.filters.map((f) => f.expr ?? f.op), ["contains", "(author_name = 'a' OR author_name = 'b')", "author_ts BETWEEN 1 AND 2"]);
  assert.deepEqual(d.sorts, [
    { key: "chars", desc: true },
    { key: "", desc: false, expr: "lower(author_name)" },
    { key: "", desc: false, expr: "author_ts DESC NULLS LAST" },
  ]);
  assert.equal(toSql(d, s), sql);
  // A hand-written aggregate groups by the other columns.
  const g = roundTrip("SELECT author_name,\n       max(length(message)) AS longest\nFROM commits\nGROUP BY author_name\nORDER BY longest DESC");
  assert.equal(g.picks[1].expr, "max(length(message))");
  // A whole WHERE with a top-level OR is one condition, bracketed once another is added beside it.
  const o = parseSql("SELECT * FROM commits WHERE author_ts > 5 OR message = 'x'", s)!;
  assert.deepEqual(o.filters.map((f) => f.expr), ["author_ts > 5 OR message = 'x'"]);
  assert.match(toSql(withFilter(s, o, { table: "commits", column: "author_name" })!, s), /WHERE author_ts > 5 OR message = 'x'$/m);
  const two = { ...o, filters: [...o.filters, { table: "commits", column: "author_name", op: "=" as const, value: "a" }] };
  assert.match(toSql(two, s), /WHERE \(author_ts > 5 OR message = 'x'\)\n {2}AND author_name = 'a'/);
  // An unknown column is the server's to report, not a reason to leave the builder.
  assert.equal(parseSql("SELECT nope FROM commits", s)?.picks[0].expr, "nope");
  assert.ok(fits(parseSql("SELECT nope FROM commits", s)!, s));
});

test("joinsFor and withTable suggest the shared keys, commit id first", () => {
  const d = { ...EMPTY, from: "commits" };
  assert.deepEqual(joinsFor(s, d, "changes").map((j) => j.column), ["commit_oid"]);
  assert.equal(withTable(s, d, "languages"), null);
  const j = withTable(s, d, "changes")!;
  assert.deepEqual(j.joins[0].left, { table: "commits", column: "commit_oid" });
  assert.deepEqual(withTable(s, EMPTY, "blobs"), { ...EMPTY, from: "blobs" });
});

test("withoutTable drops the table, the joins leaning on it and its picks", () => {
  const d: Design = {
    ...EMPTY,
    from: "commits",
    joins: [
      { table: "path_changes", left: { table: "commits", column: "commit_oid" }, column: "commit_oid", outer: false },
      { table: "file_versions", left: { table: "path_changes", column: "path" }, column: "path", outer: false },
    ],
    picks: [{ table: "commits", column: "author_name", agg: "", grain: "" }, { table: "file_versions", column: "path", agg: "", grain: "" }],
    sorts: [{ key: "path", desc: false }],
  };
  const out = withoutTable(d, "path_changes");
  assert.deepEqual(out.joins, []);
  assert.deepEqual(out.picks.map((p) => p.column), ["author_name"]);
  assert.deepEqual(out.sorts, []);
  assert.deepEqual(withoutTable(d, "commits"), EMPTY);
});

test("outputNames keeps names unique and says the table for twins", () => {
  const d: Design = {
    ...EMPTY,
    from: "changes",
    joins: [{ table: "path_changes", left: { table: "changes", column: "path" }, column: "path", outer: false }],
    picks: [
      { table: "changes", column: "path", agg: "", grain: "" },
      { table: "path_changes", column: "path", agg: "", grain: "" },
      { table: "", column: "*", agg: "count", grain: "" },
      { table: "", column: "*", agg: "count", grain: "" },
    ],
  };
  assert.deepEqual(outputNames(d), ["changes_path", "path_changes_path", "count", "count_2"]);
});

test("explain says each clause in one plain line", () => {
  const lines = explain(STARTERS[1].design);
  assert.deepEqual(lines.map((l) => l.clause), ["SELECT", "FROM", "GROUP BY", "ORDER BY", "LIMIT"]);
  assert.equal(lines[0].text, "Show author_name and the number of rows.");
  assert.equal(lines[3].text, "Sort by commits, largest first.");
  assert.deepEqual(explain(EMPTY), []);
  const month = explain(STARTERS[0].design).find((l) => l.clause === "GROUP BY");
  assert.equal(month?.text, "Put rows with the same month of author_ts together: one answer row per group.");
});

test("dropping a column on a clause adds its table, and the column in the shape that clause wants", () => {
  const d = withPick(s, EMPTY, { table: "commits", column: "author_name" })!;
  assert.equal(toSql(d, s), "SELECT author_name\nFROM commits\nLIMIT 100");
  assert.equal(withPick(s, d, { table: "commits", column: "author_name" }), d);
  assert.equal(withPick(s, d, { table: "languages", column: "language" }), null);
  // A filter waits for its value before it becomes SQL.
  const f = withFilter(s, d, { table: "commits", column: "author_ts" })!;
  assert.deepEqual(f.filters, [{ table: "commits", column: "author_ts", op: ">=", value: "" }]);
  assert.equal(toSql(f, s), toSql(d, s));
  assert.equal(withFilter(s, d, { table: "commits", column: "message" })!.filters[0].op, "contains");
  // Grouping by a time cuts it to the month and counts the rows.
  const g = withGroup(s, EMPTY, { table: "commits", column: "author_ts" })!;
  assert.equal(toSql(g, s), "SELECT strftime(to_timestamp(author_ts), '%Y-%m') AS month,\n       count(*) AS rows\nFROM commits\nGROUP BY strftime(to_timestamp(author_ts), '%Y-%m')\nLIMIT 100");
  // Sorting by a column from another table joins it and shows it.
  const o = withSort(s, d, { table: "changes", column: "path" })!;
  assert.equal(o.joins[0].column, "commit_oid");
  assert.deepEqual(o.sorts, [{ key: "path", desc: false }]);
  assert.match(toSql(o, s), /ORDER BY changes\.path$/m);
});

test("settle: a grouped or DISTINCT answer sorts only by what it shows", () => {
  // SELECT * FROM commits ORDER BY author_ts, then grouped by a joined column: the sort can no longer apply.
  const star = withSort(s, withTable(s, EMPTY, "commits")!, { table: "commits", column: "author_ts" })!;
  assert.deepEqual(star.sorts, [{ key: "", desc: false, ref: { table: "commits", column: "author_ts" } }]);
  assert.deepEqual(settle(star), { design: star, dropped: [] });
  const grouped = settle(withGroup(s, star, { table: "changes", column: "path" })!);
  assert.deepEqual(grouped.dropped, ["author_ts"]);
  assert.deepEqual(grouped.design.sorts, []);
  assert.doesNotMatch(toSql(grouped.design, s), /ORDER BY/);
  // Grouped by the very column it sorted on: the sort moves onto the shown key.
  const byName = withSort(s, withTable(s, EMPTY, "commits")!, { table: "commits", column: "author_name" })!;
  const kept = settle(withGroup(s, { ...byName, sorts: [{ ...byName.sorts[0], desc: true }] }, { table: "commits", column: "author_name" })!);
  assert.deepEqual(kept.dropped, []);
  assert.deepEqual(kept.design.sorts, [{ key: "author_name", desc: true }]);
  assert.match(toSql(kept.design, s), /GROUP BY author_name\nORDER BY author_name DESC/);
  // DISTINCT over chosen columns: the same rule; DISTINCT over SELECT * keeps any column sort.
  const shown = withPick(s, star, { table: "commits", column: "message" })!;
  assert.deepEqual(settle({ ...shown, distinct: true }).dropped, ["author_ts"]);
  assert.deepEqual(settle({ ...star, distinct: true }).dropped, []);
});

test("readTyped: a parsable text gives its design, an unparsable one keeps the old design and says by hand, an empty one says nothing", () => {
  const prev = STARTERS[0].design;
  const ok = readTyped("select author_name from commits limit 5", s, prev);
  assert.equal(ok.hand, false);
  assert.deepEqual(ok.design, parseSql("select author_name from commits limit 5", s));
  const odd = readTyped("select author_name from commits group by 1 having count(*) > 1", s, prev);
  assert.deepEqual(odd, { design: prev, hand: true });
  assert.deepEqual(readTyped("  ", s, prev), { design: prev, hand: false });
});
