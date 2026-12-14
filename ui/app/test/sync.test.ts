// Keeping repositories in the lake, in words (src/sync.ts). Written for ahto on 2026-11-24 (atlas/prd/0002, chunk 20).
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import assert from "node:assert/strict";
import { test } from "node:test";
import { ApiError, refusalReason } from "../src/api.ts";
import { refusalText } from "../src/functions.ts";
import { RepositorySchema, SyncJobSchema, SyncResultSchema } from "../src/gen/ahto/source/v1/source_pb.ts";
import {
  crawlCommand,
  folderCrumbs,
  goDuration,
  intervalChoices,
  intervalText,
  isFolder,
  jobActive,
  jobSeconds,
  jobTime,
  kindOf,
  MAX_INTERVAL,
  parentPath,
  refsFrom,
  resultText,
  shortPath,
  spanText,
  stageIndex,
  stageText,
  syncOf,
  foldersHidden,
  syncRefusal,
  untilText,
} from "../src/sync.ts";

const job = (o: Parameters<typeof create<typeof SyncJobSchema>>[1]) => create(SyncJobSchema, o);

test("spanText and intervalText: at most two units, the common ones by name", () => {
  assert.equal(spanText(0), "0 s");
  assert.equal(spanText(45), "45 s");
  assert.equal(spanText(60), "1 min");
  assert.equal(spanText(9000), "2 h 30 min");
  assert.equal(spanText(86_400), "1 day");
  assert.equal(spanText(30 * 86_400), "30 days");
  assert.equal(intervalText(0), "Off");
  assert.equal(intervalText(60), "Every minute");
  assert.equal(intervalText(3600), "Every hour");
  assert.equal(intervalText(21_600), "Every 6 h");
  assert.equal(intervalText(604_800), "Every week");
  assert.equal(intervalText(9000), "Every 2 h 30 min");
});

test("intervalChoices: Off and the presets, sorted, with a CLI-set interval added once", () => {
  const plain = intervalChoices();
  assert.equal(plain[0], 0);
  assert.deepEqual(plain, [...plain].sort((a, b) => a - b));
  assert.ok(plain.includes(2_592_000));
  assert.deepEqual(intervalChoices(3600), plain);
  const odd = intervalChoices(9000);
  assert.equal(odd.length, plain.length + 1);
  assert.ok(odd.includes(9000));
});

test("untilText: due now at or past the time, seconds under a minute, else whole minutes", () => {
  const now = 1_000_000;
  assert.equal(untilText(now, now), "due now");
  assert.equal(untilText(now - 5000, now), "due now");
  assert.equal(untilText(now + 30_000, now), "in 30 s");
  assert.equal(untilText(now + 4 * 60_000 + 20_000, now), "in 4 min");
  assert.equal(untilText(now + 2 * 3_600_000, now), "in 2 h");
});

test("jobActive, stageText and stageIndex follow a job from queued to how it ended", () => {
  const queued = job({ state: "queued", kind: "add" });
  const crawl = job({ state: "running", stage: "crawling", kind: "add" });
  const fetch = job({ state: "running", stage: "crawling", kind: "sync" });
  const derive = job({ state: "running", stage: "deriving", kind: "sync" });
  const done = job({ state: "done", result: create(SyncResultSchema, { status: "published" }) });
  const same = job({ state: "done", result: create(SyncResultSchema, { status: "unchanged" }) });
  const failed = job({ state: "failed", error: "boom" });
  assert.deepEqual([queued, crawl, done, failed].map(jobActive), [true, true, false, false]);
  assert.equal(jobActive(undefined), false);
  assert.equal(stageText(queued), "Queued");
  assert.equal(stageText(crawl), "Reading its history");
  assert.equal(stageText(fetch), "Fetching new commits");
  assert.equal(stageText(derive), "Building the read models");
  assert.equal(stageText(job({ state: "running", stage: "parsing" })), "Parsing the source files");
  assert.equal(stageText(job({ state: "running", stage: "" })), "Running");
  assert.equal(stageText(done), "Done");
  assert.equal(stageText(same), "Nothing new");
  assert.equal(stageText(failed), "Failed");
  assert.equal(stageIndex(queued), 0);
  assert.equal(stageIndex(job({ state: "running", stage: "" })), 1);
  assert.equal(stageIndex(crawl), 2);
  assert.equal(stageIndex(job({ state: "running", stage: "parsing" })), 4);
  assert.equal(stageIndex(done), -1);
});

test("resultText: what a crawl wrote, in a sentence", () => {
  assert.equal(resultText(undefined), "");
  assert.equal(resultText(create(SyncResultSchema, { status: "unchanged" })), "Nothing new since the last sync.");
  assert.equal(resultText(create(SyncResultSchema, { status: "published" })), "Read; no new commits.");
  assert.equal(resultText(create(SyncResultSchema, { status: "published", newCommits: 1n })), "1 new commit.");
  assert.equal(
    resultText(create(SyncResultSchema, { status: "published", newCommits: 1200n, newFileVersions: 40n, newTags: 1n })),
    "1,200 new commits, 40 new file versions and 1 new tag.",
  );
});

test("jobTime and jobSeconds: finish, else start, else queue; a duration only with both ends", () => {
  const q = timestampFromMs(1_000);
  const s = timestampFromMs(2_000);
  const f = timestampFromMs(9_500);
  assert.equal(jobTime(job({ queueTime: q })), 1_000);
  assert.equal(jobTime(job({ queueTime: q, startTime: s })), 2_000);
  assert.equal(jobTime(job({ queueTime: q, startTime: s, finishTime: f })), 9_500);
  assert.equal(jobTime(job({})), 0);
  assert.equal(jobSeconds(job({ startTime: s })), null);
  assert.equal(jobSeconds(job({ startTime: s, finishTime: f })), 7.5);
});

test("syncOf reads a repository's schedule and sync times", () => {
  const r = create(RepositorySchema, {
    id: "abc",
    name: "github.com/x/y",
    syncIntervalSeconds: 3600n,
    lastSyncTime: timestampFromMs(5_000),
    lastSyncStatus: "published",
  });
  assert.deepEqual(syncOf(r), { id: "abc", interval: 3600, last: 5_000, lastStatus: "published", next: undefined, job: undefined });
});

test("refsFrom, isFolder and kindOf read the add form", () => {
  assert.deepEqual(refsFrom(" main, dev  release/1.2,,"), ["main", "dev", "release/1.2"]);
  assert.deepEqual(refsFrom(""), []);
  for (const f of ["/Users/me/code", "~/code", "~"]) assert.equal(isFolder(f), true, f);
  for (const u of ["https://github.com/x/y", "git@github.com:x/y.git", "github.com/x/y", "./code"]) assert.equal(isFolder(u), false, u);
  assert.equal(kindOf(" ~/src "), "folder");
  assert.equal(kindOf("github.com/x/y"), "url");
});

test("shortPath, folderCrumbs and parentPath name the picker's folders", () => {
  const home = "/Users/me";
  assert.equal(shortPath("/Users/me", home), "~");
  assert.equal(shortPath("/Users/me/code/x", home), "~/code/x");
  assert.equal(shortPath("/Users/meta/x", home), "/Users/meta/x");
  assert.equal(shortPath("/opt", ""), "/opt");
  assert.deepEqual(folderCrumbs("/Users/me/code/x", home), [
    { name: "~", path: "/Users/me" },
    { name: "code", path: "/Users/me/code" },
    { name: "x", path: "/Users/me/code/x" },
  ]);
  assert.deepEqual(folderCrumbs("/Users/me", home), [{ name: "~", path: "/Users/me" }]);
  assert.deepEqual(folderCrumbs("/", home), [{ name: "/", path: "/" }]);
  assert.deepEqual(folderCrumbs("/opt/src", home), [
    { name: "/", path: "/" },
    { name: "opt", path: "/opt" },
    { name: "src", path: "/opt/src" },
  ]);
  assert.equal(parentPath("~/code/my-fun"), "~/code");
  assert.equal(parentPath("~/code/"), "~");
  assert.equal(parentPath("/opt"), "/");
  for (const top of ["~", "/", "", "  "]) assert.equal(parentPath(top), "", top);
});

test("goDuration writes an interval as --sync-every takes it", () => {
  assert.equal(goDuration(0), "off");
  assert.equal(goDuration(-5), "off");
  assert.equal(goDuration(60), "1m");
  assert.equal(goDuration(300), "5m");
  assert.equal(goDuration(5400), "90m");
  assert.equal(goDuration(3600), "1h");
  assert.equal(goDuration(86_400), "24h");
  assert.equal(goDuration(7 * 86_400), "168h");
  assert.equal(goDuration(MAX_INTERVAL), "720h");
  assert.equal(goDuration(90), "90s");
});

test("crawlCommand writes the ahto crawl an add would run, schedule included, quoting what a shell would read", () => {
  const base = { url: "", depth: 0, branches: [], tags: [], allBranches: false, intervalSeconds: 300 };
  assert.equal(crawlCommand(base), "ahto crawl --sync-every 5m <url or folder>");
  assert.equal(crawlCommand({ ...base, url: " github.com/x/y ", depth: 50 }), "ahto crawl --depth 50 --sync-every 5m github.com/x/y");
  assert.equal(crawlCommand({ ...base, url: "u", allBranches: true, branches: ["ignored"], intervalSeconds: 0 }), "ahto crawl --all-branches --sync-every off u");
  assert.equal(crawlCommand({ ...base, url: "u", intervalSeconds: 86_400 }), "ahto crawl --sync-every 24h u");
  assert.equal(
    crawlCommand({ ...base, url: "~/My Code", branches: ["main", "it's"], tags: ["v1"] }),
    "ahto crawl --branch main --branch 'it'\\''s' --tag v1 --sync-every 5m '~/My Code'",
  );
});

test("syncRefusal explains the refusals the server gives, and keeps its own line", () => {
  assert.match(syncRefusal(new ApiError("folders are refused", 403, "permission_denied"), true), /Git URLs only/);
  assert.match(syncRefusal(new ApiError("folders are refused", 403), true), /Git URLs only/);
  const signIn = "sign in, use the write token, or call from this machine";
  assert.equal(syncRefusal(new ApiError(signIn, 403, "permission_denied"), false), signIn);
  assert.equal(syncRefusal(new ApiError(signIn, 403), false), signIn);
  assert.equal(syncRefusal(new ApiError("no repo x", 404, "not_found"), false), "The lake has no such repository any more. no repo x");
  assert.equal(syncRefusal(new ApiError("full", 429), true), "The server is busy with other syncs. full");
  assert.equal(syncRefusal(new ApiError("rpc error: code = InvalidArgument desc = invalid: bad depth", 400), false), "bad depth");
  assert.equal(syncRefusal(new Error("offline"), false), "offline");
});

const info = (reason: string, domain = "ahto") => [{ "@type": "type.googleapis.com/google.rpc.ErrorInfo", reason, domain }];
const refused = (msg: string, details?: unknown[]) => new ApiError(msg, 403, "permission_denied", undefined, details);

test("a refused write says its cause from the ErrorInfo reason, never from the message", () => {
  const folder = syncRefusal(refused("any text", info("folder_on_remote")), true);
  assert.match(folder, /only on the machine the gateway runs on/);
  assert.match(folder, /Git URL/);
  assert.match(syncRefusal(refused("any text", info("remote_write")), true), /accepts remote clients and sign-in is off/);
  assert.match(syncRefusal(refused("any text", info("write_token_required")), false), /ahto write-token/);
  // The message does not matter: a folder text with the remote-write reason is the remote-write words.
  assert.equal(syncRefusal(refused("adding a folder on the server is off", info("remote_write")), true), refusalReason(refused("", info("remote_write"))));
  // Settings and functions use the same mapping.
  assert.equal(refusalText(refused("x", info("remote_write"))), refusalReason(refused("", info("remote_write"))));
});

test("an unknown reason, no details, or another domain falls back to today's wording", () => {
  const own = "sign in, use the write token, or call from this machine";
  assert.equal(syncRefusal(refused(own, info("something_new")), false), own);
  assert.match(syncRefusal(refused("folders are refused", info("something_new")), true), /Git URLs only/);
  assert.equal(syncRefusal(refused(own), false), own);
  assert.match(syncRefusal(refused("folders are refused", []), true), /Git URLs only/);
  assert.equal(syncRefusal(refused(own, info("remote_write", "other")), false), own);
  assert.match(syncRefusal(refused("folders are refused", info("folder_on_remote", "other")), true), /Git URLs only/);
  assert.equal(refusalReason(new Error("x")), "");
  assert.match(refusalText(refused("x", info("nope"))), /does not add functions from a folder/);
});

test("the folder picker hides on a 403 with no reason or folder_on_remote, and on no other refusal", () => {
  assert.equal(foldersHidden(refused("listing folders is off")), true);
  assert.equal(foldersHidden(refused("x", info("folder_on_remote"))), true);
  assert.equal(foldersHidden(refused("x", info("remote_write"))), false);
  assert.equal(foldersHidden(refused("x", info("write_token_required"))), false);
  assert.equal(foldersHidden(refused("x", info("folder_on_remote", "other"))), true);
  assert.equal(foldersHidden(new ApiError("boom", 500)), false);
  assert.equal(foldersHidden(new Error("offline")), false);
});

test("a reason that names an inherited property is no refusal", () => {
  for (const r of ["constructor", "toString", "__proto__", "hasOwnProperty"]) assert.equal(refusalReason(refused("x", info(r))), "");
  for (const r of ["folder_on_remote", "remote_write", "write_token_required"]) assert.notEqual(refusalReason(refused("x", info(r))), "");
});
