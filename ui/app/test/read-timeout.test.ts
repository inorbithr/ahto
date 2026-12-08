// A Security read that never answers ends in an error (ReadTimeout), so the tab shows ReadFailed with Try again.
import assert from "node:assert/strict";
import { test } from "node:test";
import { ReadTimeout, within } from "../src/read-timeout.ts";

test("within: an answer in time passes, a late or missing one rejects with ReadTimeout, an error passes through", async () => {
  assert.equal(await within(Promise.resolve(7), 50), 7);
  await assert.rejects(within(new Promise(() => {}), 20), (e: Error) => e instanceof ReadTimeout && /within 0 s/.test(e.message));
  await assert.rejects(within(new Promise((ok) => setTimeout(ok, 80)), 20), ReadTimeout);
  await assert.rejects(within(Promise.reject(new Error("502 Bad Gateway")), 50), /502/);
});
