import assert from "node:assert/strict";
import { once } from "node:events";
import { createServer } from "node:http";
import type { AddressInfo } from "node:net";
import { test } from "node:test";

import { Client } from "../src/client.ts";
import { tempFile, write } from "../test/helpers.ts";
import { handler } from "./server.ts";

test("the demo answers with the greeting, the flag and the variant", async (t) => {
  const path = tempFile();
  write(path, 1, "greeting", '"good morning"', "demo");
  write(path, 2, "new_checkout", '{"rollout":10,"rules":[{"attribute":"country","in":["NG"],"on":true}]}', "demo");
  write(path, 3, "button_color", '{"variants":[{"name":"blue","weight":50},{"name":"green","weight":50}]}', "demo");
  const c = new Client(path);
  const server = createServer(handler(c)).listen(0, "127.0.0.1");
  t.after(() => {
    server.close();
    c.close();
  });
  await once(server, "listening");
  const base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
  const get = async (path: string) => (await fetch(base + path)).text();

  assert.equal(await get("/"), "good morning\n");
  // The same three answers the Go demo gives (see the README): ada is in
  // bucket 433 of this flag and user-1 in 6742.
  assert.equal(await get("/flag?user=ada"), "on\n");
  assert.equal(await get("/flag?user=user-1"), "off\n");
  assert.equal(await get("/flag?user=user-1&country=NG"), "on\n");
  // In this experiment ada is in bucket 2958 (the first half) and user-1 in 7683.
  assert.equal(await get("/variant?user=ada"), "blue\n");
  assert.equal(await get("/variant?user=user-1"), "green\n");
  assert.equal((await fetch(base + "/nothing-here")).status, 404);
  assert.equal((await fetch(base + "/healthz")).status, 200);
});

test("the demo reports unhealthy when the greeting is empty", async (t) => {
  const path = tempFile();
  write(path, 1, "greeting", '""', "demo");
  const c = new Client(path);
  const server = createServer(handler(c)).listen(0, "127.0.0.1");
  t.after(() => {
    server.close();
    c.close();
  });
  await once(server, "listening");
  const base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
  assert.equal((await fetch(base + "/healthz")).status, 503);
});
