import { createHash } from "node:crypto";

// How many slices the units of one flag are cut into. With 10,000, one
// bucket is 0.01% of the units, the smallest step a rollout can take.
const BUCKETS = 10000;

// bucket places a unit (a user ID, say) in one of the 10,000 buckets of one
// flag. key is "<tenant>/<flag key>". This is the same function as bucket in
// the Go client (client/flag.go), and testvectors/vectors.json holds answers
// both must give.
export function bucket(key: string, unit: string): number {
  // The same text always hashes to the same bytes, in every pod and every
  // language, so no assignment is stored anywhere. "utf8" is spelled out
  // because Go hashes the UTF-8 bytes of a string.
  const sum = createHash("sha256").update(`${key}:${unit}`, "utf8").digest();
  // The first four bytes as one unsigned number, highest byte first ("BE",
  // big-endian), as in Go. The remainder is 0 to 9,999.
  return sum.readUInt32BE(0) % BUCKETS;
}

// The value of a config whose schema type is "flag".
export type Flag = {
  rollout: number; // the percentage of units that get the flag, 0 to 100
  rules?: Rule[];
};

// A rule decides the flag for the units whose attribute has one of the listed
// values, whatever the rollout says: on for an allow-list, off for a block-list.
export type Rule = { attribute: string; in: string[]; on: boolean };

// isFlag tells a flag's value from any other config's.
export function isFlag(value: unknown): value is Flag {
  return typeof value === "object" && value !== null && typeof (value as Flag).rollout === "number";
}

// flagOn decides the flag for one unit: the first rule that matches decides;
// with no match, the unit is on when its bucket is below the rollout.
export function flagOn(flag: Flag, key: string, unit: string, attributes: Record<string, string>): boolean {
  for (const rule of flag.rules ?? []) {
    // hasOwn: only what the caller put in, not "constructor" and the like.
    if (Object.hasOwn(attributes, rule.attribute) && rule.in.includes(attributes[rule.attribute])) {
      return rule.on;
    }
  }
  // One percent is 100 buckets, so 10% is buckets 0 to 999. Raising the
  // rollout only adds buckets at the top, so a unit that is on stays on.
  return bucket(key, unit) < flag.rollout * 100;
}
