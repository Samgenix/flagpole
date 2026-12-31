"use client";

import { REFRESH_MS, usePolled } from "./use-polled";

// One row of GET /v1/flags on the flagpole server: the latest version of a
// config whose type is flag or experiment.
type Row = {
  seq: number; // the config version that set this state
  tenant: string;
  key: string;
  schema: { type: "flag" | "experiment" };
  value: Flag | Experiment;
  author: string;
  created_at: string;
};

type Flag = {
  rollout: number; // percentage of users who get the flag
  rules?: { attribute: string; in: string[]; on: boolean }[];
};

type Experiment = { variants: { name: string; weight: number }[] };

export default function FlagsTable() {
  const { data, failed } = usePolled<{ flags: Row[] }>("/api/flags");
  const rows = data ? data.flags : null; // null until the first answer

  return (
    <section aria-labelledby="flags-heading">
      <h2 id="flags-heading">Flags and experiments</h2>

      {failed && (
        <p role="alert" className="problem">
          Cannot reach the flagpole server.
          {rows ? " The table shows the last list received." : ""} Trying again
          every {REFRESH_MS / 1000} seconds.
        </p>
      )}

      {/* Read out by screen readers only when the sentence changes. */}
      <p aria-live="polite">{rows ? summary(rows) : failed ? "" : "Loading…"}</p>

      {rows && rows.length > 0 && (
        // tabIndex: a keyboard user can focus the box and scroll it with the arrow keys.
        <div className="scroll" tabIndex={0} role="group" aria-labelledby="flags-caption">
          <table>
            <caption id="flags-caption">Each flag and experiment, and its current state</caption>
            <thead>
              <tr>
                <th scope="col">Name</th>
                <th scope="col">Kind</th>
                <th scope="col">State</th>
                <th scope="col" className="number">Version</th>
                <th scope="col">Changed</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => (
                <tr key={`${r.tenant}/${r.key}`}>
                  <th scope="row">{r.tenant}/{r.key}</th>
                  <td>{r.schema.type}</td>
                  <td className="wrap">{"variants" in r.value ? experimentState(r.value) : flagState(r.value)}</td>
                  <td className="number">{r.seq}</td>
                  <td>
                    <time dateTime={r.created_at}>{new Date(r.created_at).toLocaleString()}</time>
                    {" by "}
                    {r.author}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      <p className="note">
        A flag is on for its percentage of users, after its rules have been
        checked. An experiment splits users between its variants by weight.
        Each service decides for a user by itself, from the copy of the config
        in its pod, so a pod applies the state shown once its version in the
        fleet table has reached the version here. The table refreshes every{" "}
        {REFRESH_MS / 1000} seconds.
      </p>
    </section>
  );
}

// flagState is a flag in words, e.g.
// "on for 10% of users; always on for country NG, GH".
function flagState(flag: Flag): string {
  const rules = (flag.rules ?? []).map(
    (r) => `always ${r.on ? "on" : "off"} for ${r.attribute} ${r.in.join(", ")}`,
  );
  return [`on for ${flag.rollout}% of users`, ...rules].join("; ");
}

// experimentState is an experiment in words, e.g. "blue 50%, green 50%".
function experimentState(experiment: Experiment): string {
  return experiment.variants.map((v) => `${v.name} ${v.weight}%`).join(", ");
}

// summary is one sentence for the whole table, e.g. "1 flag and 2 experiments."
function summary(rows: Row[]): string {
  if (rows.length === 0) {
    return "No flags or experiments have been applied.";
  }
  const flags = rows.filter((r) => r.schema.type === "flag").length;
  const experiments = rows.length - flags;
  return `${flags} ${flags === 1 ? "flag" : "flags"} and ${experiments} ${experiments === 1 ? "experiment" : "experiments"}.`;
}
