import assert from "node:assert/strict";
import { once } from "node:events";
import { createServer } from "node:http";
import type { AddressInfo } from "node:net";
import { test } from "node:test";
import { setTimeout as sleep } from "node:timers/promises";

import { Client } from "../src/client.ts";
import { tempFile, write } from "./helpers.ts";

const experiment = '{"variants":[{"name":"blue","weight":50},{"name":"green","weight":50}]}';

test("the first assignment of a unit sends one exposure event to the agent", async (t) => {
  // Stands in for the agent: keeps every event posted to /v1/exposures.
  const events: { experiment: string; variant: string; unit: string; time: string }[] = [];
  const agent = createServer(async (req, res) => {
    assert.equal(`${req.method} ${req.url}`, "POST /v1/exposures");
    let body = "";
    for await (const chunk of req) body += chunk;
    events.push(...JSON.parse(body));
    res.writeHead(202).end();
  }).listen(0, "127.0.0.1");
  await once(agent, "listening");

  const path = tempFile();
  write(path, 1, "button_color", experiment, "demo");
  const c = new Client(path, 1000, `http://127.0.0.1:${(agent.address() as AddressInfo).port}`);
  t.after(() => {
    c.close();
    agent.close();
  });

  const before = Date.now();
  // ada is asked for three times, user-1 once: two assignments.
  assert.equal(c.variant("demo", "button_color", "ada", "none"), "blue");
  assert.equal(c.variant("demo", "button_color", "ada", "none"), "blue");
  assert.equal(c.variant("demo", "button_color", "user-1", "none"), "green");
  assert.equal(c.variant("demo", "button_color", "ada", "none"), "blue");
  // Not an assignment: no such experiment, so the default came back.
  assert.equal(c.variant("demo", "no_such_experiment", "ada", "none"), "none");

  for (let i = 0; i < 100 && events.length < 2; i++) await sleep(10);
  await sleep(50); // time for an event too many to arrive
  assert.deepEqual(
    events.map(({ time, ...rest }) => rest),
    [
      { experiment: "demo/button_color", variant: "blue", unit: "ada" },
      { experiment: "demo/button_color", variant: "green", unit: "user-1" },
    ],
  );
  for (const e of events) {
    const at = Date.parse(e.time);
    assert.ok(at >= before && at <= Date.now(), `time ${e.time} is not the time of the assignment`);
  }
});

test("an agent that is gone does not slow or break an assignment", async (t) => {
  const path = tempFile();
  write(path, 1, "button_color", experiment, "demo");
  // Nothing listens on port 1.
  const c = new Client(path, 1000, "http://127.0.0.1:1");
  t.after(() => c.close());
  t.mock.method(console, "error", () => {}); // the lost events are logged; keep the test output clean

  const start = performance.now();
  for (let i = 0; i < 2000; i++) {
    assert.notEqual(c.variant("demo", "button_color", `unit-${i}`, "none"), "none");
  }
  const took = performance.now() - start;
  t.diagnostic(`2000 assignments with the agent gone: ${took.toFixed(1)} ms`);
  assert.ok(took < 1000, `2000 assignments took ${took} ms`);
  await sleep(200); // the failed requests end here, inside the test
});
