"use client";

import { REFRESH_MS, usePolled } from "./use-polled";

// One row of GET /v1/exposures on the flagpole server: how many units,
// usually users, have been shown one variant of one experiment.
type Count = {
  experiment: string; // "<tenant>/<key>"
  variant: string;
  units: number;
};

export default function ExposuresTable() {
  const { data, failed } = usePolled<{ exposures: Count[] }>("/api/exposures");
  const rows = data ? data.exposures : null; // null until the first answer

  // Units per experiment, to show each variant's share of it.
  const totals = new Map<string, number>();
  for (const r of rows ?? []) {
    totals.set(r.experiment, (totals.get(r.experiment) ?? 0) + r.units);
  }

  return (
    <section aria-labelledby="exposures-heading">
      <h2 id="exposures-heading">Exposures</h2>

      {failed && (
        <p role="alert" className="problem">
          Cannot reach the flagpole server.
          {rows ? " The table shows the last counts received." : ""} Trying
          again every {REFRESH_MS / 1000} seconds.
        </p>
      )}

      {/* Read out by screen readers only when the sentence changes. */}
      <p aria-live="polite">{rows ? summary(rows) : failed ? "" : "Loading…"}</p>

      {rows && rows.length > 0 && (
        // tabIndex: a keyboard user can focus the box and scroll it with the arrow keys.
        <div className="scroll" tabIndex={0} role="group" aria-labelledby="exposures-caption">
          <table>
            <caption id="exposures-caption">Users shown each variant of each experiment</caption>
            <thead>
              <tr>
                <th scope="col">Experiment</th>
                <th scope="col">Variant</th>
                <th scope="col" className="number">Users</th>
                <th scope="col" className="number">Share</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => (
                <tr key={`${r.experiment} ${r.variant}`}>
                  <th scope="row">{r.experiment}</th>
                  <td>{r.variant}</td>
                  <td className="number">{r.units.toLocaleString()}</td>
                  <td className="number">{((100 * r.units) / totals.get(r.experiment)!).toFixed(1)}%</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      <p className="note">
        The first time a service assigns a user to a variant, it reports an
        exposure event. The events travel through Kafka, which can deliver
        one more than once, and several pods can report the same user. The
        server stores one row per user and experiment, so each user is
        counted once. Share is a variant&apos;s part of the users counted for
        its experiment, to compare with its weight in the table above. The
        table refreshes every {REFRESH_MS / 1000} seconds.
      </p>
    </section>
  );
}

// summary is one sentence for the whole table, e.g. "128 users counted in 1 experiment."
function summary(rows: Count[]): string {
  if (rows.length === 0) {
    return "No exposures yet: no service has assigned a user to an experiment variant.";
  }
  const users = rows.reduce((sum, r) => sum + r.units, 0);
  const experiments = new Set(rows.map((r) => r.experiment)).size;
  return `${users.toLocaleString()} ${users === 1 ? "user" : "users"} counted in ${experiments} ${experiments === 1 ? "experiment" : "experiments"}.`;
}
