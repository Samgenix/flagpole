import assert from "node:assert/strict";
import { test } from "node:test";

import { assign, bucket, flagOn } from "../src/flag.ts";
import { vectors } from "./helpers.ts";

// The same cases the Go client is tested with: if both suites pass, the two
// languages give every one of these users the same answer.
test("shared vectors: buckets", () => {
  assert.ok(vectors.buckets.length > 0);
  for (const c of vectors.buckets) {
    assert.equal(bucket(c.key, c.unit), c.bucket, `bucket("${c.key}", "${c.unit}")`);
  }
});

test("shared vectors: flags", () => {
  assert.ok(vectors.flags.length > 0);
  for (const c of vectors.flags) {
    assert.equal(flagOn(c.flag, c.key, c.unit, c.attributes), c.on, c.name);
  }
});

test("a rule cannot be matched by a property every object has", () => {
  const flag = { rollout: 0, rules: [{ attribute: "constructor", in: ["x"], on: true }] };
  assert.equal(flagOn(flag, "demo/new_checkout", "ada", {}), false);
});

test("shared vectors: variants", () => {
  assert.ok(vectors.variants.length > 0);
  for (const c of vectors.variants) {
    assert.equal(assign(c.experiment, c.key, c.unit), c.variant, c.name);
  }
});
