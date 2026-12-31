import assert from "node:assert/strict";
import { test } from "node:test";
import { setTimeout as sleep } from "node:timers/promises";

import { Client } from "../src/client.ts";
import { tempFile, write } from "./helpers.ts";

test("getters return the value or the default", (t) => {
  const path = tempFile();
  write(path, 1, "new_ui", "true");
  write(path, 2, "timeout_ms", "250");
  write(path, 3, "greeting", '"hi"');
  write(path, 4, "http", '{"retries":3}');
  const c = new Client(path);
  t.after(() => c.close());

  assert.equal(c.bool("checkout", "new_ui", false), true);
  assert.equal(c.number("checkout", "timeout_ms", 1), 250);
  assert.equal(c.string("checkout", "greeting", "default"), "hi");
  assert.deepEqual(c.json("checkout", "http", {}), { retries: 3 });

  // A config that is not in the file gives the caller's default.
  assert.equal(c.string("checkout", "missing", "default"), "default");
  assert.equal(c.number("other-tenant", "timeout_ms", 1), 1);
  assert.deepEqual(c.json("checkout", "missing", []), []);
  // So does a config of another type: a wrong default beats a crash.
  assert.equal(c.bool("checkout", "timeout_ms", true), true);
  assert.equal(c.string("checkout", "timeout_ms", "default"), "default");
});

test("refreshes when the file changes", async (t) => {
  const path = tempFile();
  write(path, 1, "greeting", '"hi"');
  const c = new Client(path, 10);
  t.after(() => c.close());
  assert.equal(c.string("checkout", "greeting", ""), "hi");

  write(path, 2, "greeting", '"hello"');
  write(path, 3, "added", "7");
  for (let waited = 0; c.string("checkout", "greeting", "") !== "hello"; waited += 10) {
    assert.ok(waited < 2000, "2s after the write the client still returns the old value");
    await sleep(10);
  }
  assert.equal(c.number("checkout", "added", 0), 7);
});

test("opening a file that does not exist fails", () => {
  assert.throws(() => new Client(tempFile()));
});

test("flag reads the file", (t) => {
  const path = tempFile();
  write(path, 1, "everyone", '{"rollout":100}');
  write(path, 2, "nobody", '{"rollout":0,"rules":[{"attribute":"country","in":["NG"],"on":true}]}');
  write(path, 3, "timeout_ms", "250");
  write(path, 4, "http", '{"retries":3}');
  const c = new Client(path);
  t.after(() => c.close());

  assert.equal(c.flag("checkout", "everyone", "user-1", {}, false), true);
  // The default must not be used for a flag that exists.
  assert.equal(c.flag("checkout", "nobody", "user-1", {}, true), false);
  assert.equal(c.flag("checkout", "nobody", "user-1", { country: "NG" }, false), true);
  // A config that is missing, or is not a flag, gives the caller's default.
  for (const key of ["missing", "timeout_ms", "http"]) {
    assert.equal(c.flag("checkout", key, "user-1", {}, true), true);
    assert.equal(c.flag("checkout", key, "user-1", {}, false), false);
  }
});

test("variant reads the file", (t) => {
  const path = tempFile();
  write(path, 1, "button_color", '{"variants":[{"name":"blue","weight":0},{"name":"green","weight":100}]}');
  write(path, 2, "new_ui", '{"rollout":100}');
  write(path, 3, "timeout_ms", "250");
  const c = new Client(path);
  t.after(() => c.close());

  assert.equal(c.variant("checkout", "button_color", "user-1", "none"), "green");
  // A config that is missing, or is not an experiment, gives the caller's default.
  for (const key of ["missing", "new_ui", "timeout_ms"]) {
    assert.equal(c.variant("checkout", key, "user-1", "none"), "none");
  }
  // And an experiment is not a flag.
  assert.equal(c.flag("checkout", "button_color", "user-1", {}, true), true);
});
