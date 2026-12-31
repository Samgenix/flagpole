import { mkdtempSync, readFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";

const repo = join(import.meta.dirname, "..", "..");

// The file layout, taken from the agent's own source so that these tests
// always run against the tables the agent really creates.
const agentSource = readFileSync(join(repo, "internal", "agent", "sqlite.go"), "utf8");
const layout = /const layout = `([^`]+)`/.exec(agentSource)![1];

// tempFile returns the path of a file, not yet created, in a new temporary directory.
export function tempFile(): string {
  return join(mkdtempSync(join(tmpdir(), "flagpole-")), "flagpole.db");
}

// write puts one config version into the file the way the agent does: a
// second connection, in write-ahead-log mode.
export function write(path: string, seq: number, key: string, value: string, tenant = "checkout"): void {
  const db = new DatabaseSync(path);
  db.exec("PRAGMA journal_mode = WAL");
  db.exec(layout);
  db.prepare(
    `INSERT INTO configs (tenant, key, seq, schema, value) VALUES (?, ?, ?, '{}', ?)
     ON CONFLICT (tenant, key) DO UPDATE SET seq = excluded.seq, value = excluded.value`,
  ).run(tenant, key, seq, value);
  db.close();
}

// The vector file the Go tests also read.
export const vectors = JSON.parse(readFileSync(join(repo, "testvectors", "vectors.json"), "utf8"));
