// The flagpole client for Node: it reads the configs that the flagpole agent
// keeps in a SQLite file beside the service. Values are held in memory, so a
// getter is a map lookup with no disk or network access, and are loaded again
// when the agent changes the file. It does the same as the Go client in
// client/, and uses only what Node ships with.
import { DatabaseSync } from "node:sqlite";

import { assign, flagOn, isExperiment, isFlag } from "./flag.ts";

export class Client {
  #db: DatabaseSync;
  #timer: NodeJS.Timeout;
  #values = new Map<string, unknown>(); // "<tenant>/<key>" -> the decoded value
  #seen: number; // the file's change counter at the last load

  // Opens the agent's file, reads every config and starts watching the file
  // for changes. It throws if the file is not there yet; in a pod the agent
  // creates it before the service container starts.
  constructor(path: string, refreshMs = 1000) {
    this.#db = new DatabaseSync(path, { readOnly: true }); // the client never writes
    this.#db.exec("PRAGMA busy_timeout = 5000"); // wait for a lock, do not fail at once
    this.#seen = this.#load();
    this.#timer = setInterval(() => this.#refresh(), refreshMs);
    this.#timer.unref(); // this timer alone does not keep the process running
  }

  // Stops watching the file. The getters keep answering from memory.
  close(): void {
    clearInterval(this.#timer);
    this.#db.close();
  }

  // PRAGMA data_version is a number SQLite changes whenever another
  // connection (here: the agent) commits a write to the file.
  #dataVersion(): number {
    return this.#db.prepare("PRAGMA data_version").get()!.data_version as number;
  }

  // Replaces the in-memory values with the file's contents and returns the
  // file's change counter as it was just before reading.
  #load(): number {
    const version = this.#dataVersion();
    const values = new Map<string, unknown>();
    for (const row of this.#db.prepare("SELECT tenant, key, value FROM configs").all()) {
      values.set(`${row.tenant}/${row.key}`, JSON.parse(row.value as string));
    }
    this.#values = values;
    return version;
  }

  // Loads the file again when its change counter has moved.
  #refresh(): void {
    try {
      if (this.#dataVersion() !== this.#seen) this.#seen = this.#load();
    } catch (err) {
      // The values in memory are still the last good ones; try again next tick.
      console.error("flagpole client: reading the file failed, keeping the cached values:", err);
    }
  }

  #get(tenant: string, key: string): unknown {
    return this.#values.get(`${tenant}/${key}`);
  }

  // Returns a boolean config, or def if it is missing or not a boolean.
  bool(tenant: string, key: string, def: boolean): boolean {
    const v = this.#get(tenant, key);
    return typeof v === "boolean" ? v : def;
  }

  // Returns a number config, or def if it is missing or not a number.
  number(tenant: string, key: string, def: number): number {
    const v = this.#get(tenant, key);
    return typeof v === "number" ? v : def;
  }

  // Returns a string config, or def if it is missing or not a string.
  string(tenant: string, key: string, def: string): string {
    const v = this.#get(tenant, key);
    return typeof v === "string" ? v : def;
  }

  // Returns a config of any type as decoded JSON, or def if it is missing.
  json(tenant: string, key: string, def: unknown): unknown {
    const v = this.#get(tenant, key);
    return v === undefined ? def : v;
  }

  // Reports whether a flag is on for a unit, usually a user ID. attributes are
  // facts about the unit that the flag's rules may name, such as
  // { country: "NG" }. The answer is worked out in this process from the
  // synced config, with no network call. def is returned when the config is
  // missing or is not a flag.
  flag(tenant: string, key: string, unit: string, attributes: Record<string, string>, def: boolean): boolean {
    const v = this.#get(tenant, key);
    return isFlag(v) ? flagOn(v, `${tenant}/${key}`, unit, attributes) : def;
  }

  // Returns the name of the experiment variant a unit, usually a user ID, is
  // assigned to. The same unit always gets the same variant while the
  // experiment's weights stay the same. def is returned when the config is
  // missing or is not an experiment.
  variant(tenant: string, key: string, unit: string, def: string): string {
    const v = this.#get(tenant, key);
    return (isExperiment(v) ? assign(v, `${tenant}/${key}`, unit) : undefined) ?? def;
  }
}
