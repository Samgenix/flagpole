// The flagpole client for Node: it reads the configs that the flagpole agent
// keeps in a SQLite file beside the service. Values are held in memory, so a
// getter is a map lookup with no disk or network access, and are loaded again
// when the agent changes the file. It does the same as the Go client in
// client/, and uses only what Node ships with.
import { DatabaseSync } from "node:sqlite";

import { assign, flagOn, isExperiment, isFlag } from "./flag.ts";

// How many exposure events wait to be sent. When the agent is slow or gone
// the queue fills and new events are dropped.
const EXPOSURE_QUEUE = 1000;
// The most events sent to the agent in one request.
const EXPOSURE_BATCH = 100;
// How many (experiment, unit) pairs the client remembers having reported.
const MAX_SEEN = 100_000;

// One exposure event as the agent expects it.
type Exposure = { experiment: string; variant: string; unit: string; time: string };

export class Client {
  #db: DatabaseSync;
  #timer: NodeJS.Timeout;
  #values = new Map<string, unknown>(); // "<tenant>/<key>" -> the decoded value
  #seen: number; // the file's change counter at the last load
  #agentUrl: string; // where exposure events go; "" sends none
  #exposed = new Set<string>(); // "<experiment>\n<unit>" pairs already queued
  #queue: Exposure[] = [];
  #sending = false; // one request to the agent at a time

  // Opens the agent's file, reads every config and starts watching the file
  // for changes. It throws if the file is not there yet; in a pod the agent
  // creates it before the service container starts. With agentUrl, for
  // example http://127.0.0.1:8081, the first time variant() assigns a unit in
  // an experiment the client also sends an exposure event to the agent there.
  constructor(path: string, refreshMs = 1000, agentUrl = "") {
    this.#agentUrl = agentUrl;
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
    const name = isExperiment(v) ? assign(v, `${tenant}/${key}`, unit) : undefined;
    if (name !== undefined) this.#record(`${tenant}/${key}`, name, unit);
    return name ?? def;
  }

  // Queues an exposure event the first time this process assigns a unit in
  // an experiment. It never waits: the sending happens after variant() has
  // returned.
  #record(experiment: string, variant: string, unit: string): void {
    const pair = `${experiment}\n${unit}`;
    if (this.#agentUrl === "" || unit === "" || this.#exposed.has(pair)) return;
    // shortcut: at the limit the set is emptied, so units are reported once
    // more; the consumer stores each pair once anyway. Upgrade to a
    // least-recently-used cache if the repeats ever cost too much.
    if (this.#exposed.size >= MAX_SEEN) this.#exposed.clear();
    this.#exposed.add(pair);
    if (this.#queue.length >= EXPOSURE_QUEUE) return; // queue full: drop the event
    this.#queue.push({ experiment, variant, unit, time: new Date().toISOString() });
    this.#send();
  }

  // Posts the queued events to the agent, up to EXPOSURE_BATCH at a time, and
  // starts again when the request ends if more have arrived. fetch returns at
  // once; the request itself runs in the background.
  #send(): void {
    if (this.#sending || this.#queue.length === 0) return;
    this.#sending = true;
    const batch = this.#queue.splice(0, EXPOSURE_BATCH);
    fetch(this.#agentUrl + "/v1/exposures", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(batch),
      signal: AbortSignal.timeout(2000), // a slower request is given up
    })
      .then((res) => {
        if (res.status !== 202) throw new Error(`the agent answered ${res.status}`);
      })
      // Exposures may be lost; a product request may not wait for them.
      .catch((err) => console.error(`flagpole client: ${batch.length} exposure events lost:`, err))
      .finally(() => {
        this.#sending = false;
        this.#send();
      });
  }
}
